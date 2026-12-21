package scripts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
)

// A script with manifest "build: pinned" is never compiled by strata: run
// and build refuse to compile it (so dirty or stray source cannot replace its
// binary), and only Install, given a candidate that was verified elsewhere,
// replaces the cached binary. The prior binary is retained and Rollback
// restores it by hash. Drift between the installed binary and the source tree
// only warns, using the same all-files SourceHash as unpinned scripts: that
// over-reports (a test-only edit warns) but never assumes what a compiler
// reads.

// BuildPinned is the manifest value of "build:" that pins a script.
const BuildPinned = "pinned"

const (
	retainedDir  = ".retained" // under BinDir: <id>/<sha256> plus <sha256>.json
	retainKeep   = 5           // prior binaries kept per script, newest first
	candSchema   = 1
	maxBinaryLen = 512 << 20
)

// installLockWait bounds how long Install and Rollback wait for another
// install or build of the same script (a variable so tests can shorten it).
var installLockWait = func() *atomic.Int64 { v := new(atomic.Int64); v.Store(int64(30 * time.Second)); return v }()

var sha256Hex = regexp.MustCompile("^[0-9a-f]{64}$")

// Pinned reports whether the script is pinned. Any build value other than
// empty or "auto" counts, so a typo fails closed (lint also rejects it).
func (s *Script) Pinned() bool { return s.BuildMode != "" && s.BuildMode != "auto" }

func errPinned(s *Script) error {
	return fail.New(fail.Usage, "verify a candidate, then: strata scripts install "+s.ID+" --candidate DIR --sha256 HASH",
		"script %s is pinned (build: %s): strata never compiles it; only scripts install replaces its binary", s.ID, s.BuildMode)
}

// InstallRecord is <bin>.install.json: what is installed and where it came from.
type InstallRecord struct {
	Schema         int    `json:"schema"`
	ID             string `json:"id"`
	SHA256         string `json:"sha256"`
	Size           int64  `json:"size"`
	MTimeNS        int64  `json:"mtime_ns"`
	ManifestSHA256 string `json:"manifest_sha256,omitempty"`
	SourceHead     string `json:"source_head,omitempty"`
	InputsDigest   string `json:"inputs_digest,omitempty"`
	SourceHash     string `json:"source_hash"`
	PreviousSHA256 string `json:"previous_sha256,omitempty"`
	Action         string `json:"action"` // install | rollback
	At             string `json:"at"`
}

func recordPath(root, id string) string { return BinPath(root, id) + ".install.json" }

func readRecord(root, id string) (InstallRecord, error) {
	var r InstallRecord
	b, err := os.ReadFile(recordPath(root, id)) //nolint:gosec // G304: engine-owned cache file
	if err != nil {
		return r, err //nolint:wrapcheck // callers test os.IsNotExist
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("install record %s: %w", id, err)
	}
	return r, nil
}

// PinnedBinary returns the installed binary of a pinned script without
// building. A missing binary is an error; anything that looks off (source
// changed since install, binary not the recorded install, no record) runs the
// installed binary and warns on warn.
func PinnedBinary(inst *config.Instance, s *Script, warn io.Writer) (string, error) {
	bin := BinPath(inst.Root, s.ID)
	fi, err := os.Stat(bin)
	if err != nil || !fi.Mode().IsRegular() {
		return "", fail.New(fail.Runtime, "verify a candidate, then: strata scripts install "+s.ID+" --candidate DIR --sha256 HASH",
			"pinned script %s has no installed binary", s.ID)
	}
	rec, rerr := readRecord(inst.Root, s.ID)
	switch {
	case rerr != nil:
		_, _ = fmt.Fprintf(warn, "strata: pinned %s has no valid install record (not installed by scripts install); provenance unknown\n", s.ID)
	case fi.Size() != rec.Size || fi.ModTime().UnixNano() != rec.MTimeNS:
		_, _ = fmt.Fprintf(warn, "strata: pinned %s binary differs from its install record (%s); reinstall or: strata scripts rollback %s\n", s.ID, short(rec.SHA256), s.ID)
	default:
		if hash, err := SourceHash(inst, s); err == nil && hash != rec.SourceHash {
			_, _ = fmt.Fprintf(warn, "strata: pinned %s: source changed since install %s (all files counted, tests included); the installed binary still runs; to replace it: build and verify a candidate, then strata scripts install %s\n", s.ID, short(rec.SHA256), s.ID)
		}
	}
	return bin, nil
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// candidateManifest is the part of crew_candidate's manifest.json Install trusts.
type candidateManifest struct {
	Schema int `json:"schema"`
	Source struct {
		Head         string   `json:"head"`
		Dirty        []string `json:"dirty_inputs"`
		InputsDigest string   `json:"inputs_digest"`
	} `json:"source"`
	Binary struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	} `json:"binary"`
	Validation map[string]string `json:"validation"`
}

// provenanceProblem says why the manifest cannot vouch for a binary hashed want ("" = it can).
func (m *candidateManifest) provenanceProblem(want string) string {
	switch {
	case m.Source.Head == "" || m.Source.InputsDigest == "":
		return "manifest has no source head or inputs digest (provenance missing)"
	case len(m.Source.Dirty) > 0:
		return fmt.Sprintf("built from a dirty tree (%d dirty inputs): commit, then build from a revision", len(m.Source.Dirty))
	case m.Validation["reproducible_rebuild"] != "ok":
		return "manifest does not record a reproducible rebuild"
	case m.Binary.SHA256 != want:
		return fmt.Sprintf("manifest binary hash %s is not the expected %s", short(m.Binary.SHA256), short(want))
	}
	return ""
}

// InstallResult reports one Install or Rollback.
type InstallResult struct {
	ID, SHA256, Previous string
	Unchanged            bool
}

// loadCandidate validates dir/manifest.json against the operator's expected
// binary hash and returns the binary bytes that were hashed (the bytes
// installed are exactly the bytes checked: no re-read).
func loadCandidate(dir, want string) ([]byte, candidateManifest, string, error) {
	var m candidateManifest
	bad := func(f string, a ...any) error {
		return fail.New(fail.Usage, "rebuild and verify the candidate, then pass its binary sha256", "candidate refused: "+f, a...)
	}
	if !sha256Hex.MatchString(want) {
		return nil, m, "", bad("--sha256 must be 64 lowercase hex digits")
	}
	mb, err := os.ReadFile(filepath.Join(dir, "manifest.json")) //nolint:gosec // G304: operator-chosen candidate dir
	if err != nil {
		return nil, m, "", bad("no readable manifest.json in %s", dir)
	}
	if err := json.Unmarshal(mb, &m); err != nil || m.Schema != candSchema {
		return nil, m, "", bad("manifest.json is not schema %d", candSchema)
	}
	if why := m.provenanceProblem(want); why != "" {
		return nil, m, "", bad("%s", why)
	}
	b, why := readCandidateBinary(dir, &m, want)
	if why != "" {
		return nil, m, "", bad("%s", why)
	}
	return b, m, digest(mb), nil
}

// readCandidateBinary reads the manifest's binary (a plain-named, regular,
// non-symlink file) and checks its hash and size; why is "" on success.
func readCandidateBinary(dir string, m *candidateManifest, want string) (b []byte, why string) {
	if m.Binary.Path == "" || m.Binary.Path != filepath.Base(m.Binary.Path) || strings.HasPrefix(m.Binary.Path, ".") {
		return nil, fmt.Sprintf("binary path %q must be a plain file name", m.Binary.Path)
	}
	bp := filepath.Join(dir, m.Binary.Path)
	fi, err := os.Lstat(bp)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > maxBinaryLen {
		return nil, fmt.Sprintf("binary %s is missing, not a regular file, or empty/oversized (symlinks refused)", bp)
	}
	if b, err = os.ReadFile(bp); err != nil { //nolint:gosec // G304: Lstat-checked regular file
		return nil, fmt.Sprintf("read binary: %v", err)
	}
	if got := digest(b); got != want || int64(len(b)) != m.Binary.Size {
		return nil, fmt.Sprintf("binary hash %s (size %d) does not match expected %s (manifest size %d): tampered or stale", short(got), len(b), short(want), m.Binary.Size)
	}
	return b, ""
}

func lockScript(inst *config.Instance, s *Script) (*fsutil.Lock, error) {
	lock, err := fsutil.LockWait(BinPath(inst.Root, s.ID)+".lock", time.Duration(installLockWait.Load()))
	if err != nil {
		return nil, fail.New(fail.Locked, "another install, rollback or build of "+s.ID+" is running; retry when it ends", "lock %s: %v", s.ID, err)
	}
	return lock, nil
}

func requirePinnedCompiled(s *Script) error {
	if !Compiled(s.Runtime) {
		return fail.New(fail.Usage, "only Go and Rust scripts have binaries", "script %s has runtime %q", s.ID, s.Runtime)
	}
	if !s.Pinned() {
		return fail.New(fail.Usage, "set `build: pinned` in script.yaml first; unpinned scripts rebuild themselves", "script %s is not pinned", s.ID)
	}
	return nil
}

// Install replaces a pinned script's binary with a verified candidate: the
// candidate's manifest must name wantSHA and carry provenance, the bytes
// hashed are the bytes written, the write is atomic, the displaced binary is
// retained under BinDir/.retained/<id>/ and the result is re-read and checked.
func Install(inst *config.Instance, s *Script, candDir, wantSHA string) (InstallResult, error) {
	res := InstallResult{ID: s.ID, SHA256: wantSHA}
	if err := requirePinnedCompiled(s); err != nil {
		return res, err
	}
	b, m, msha, err := loadCandidate(candDir, wantSHA)
	if err != nil {
		return res, err
	}
	lock, err := lockScript(inst, s)
	if err != nil {
		return res, err
	}
	defer func() { _ = lock.Unlock() }()
	prev, err := retainCurrent(inst, s, wantSHA)
	if err != nil {
		return res, err
	}
	res.Previous = prev
	if prev == wantSHA { // reinstalling the same bytes: keep the real previous, so rollback still goes back
		res.Unchanged = true
		if old, err := readRecord(inst.Root, s.ID); err == nil {
			prev = old.PreviousSHA256
		} else {
			prev = ""
		}
	}
	res.Previous = prev
	if err := commitBinary(inst, s, b, InstallRecord{
		ManifestSHA256: msha, SourceHead: m.Source.Head, InputsDigest: m.Source.InputsDigest,
		PreviousSHA256: prev, Action: "install",
	}); err != nil {
		return res, err
	}
	return res, nil
}

// Rollback reinstalls a retained binary (default: the recorded previous one),
// retaining the displaced one so a rollback can itself be rolled back.
func Rollback(inst *config.Instance, s *Script, sha string) (InstallResult, error) {
	res := InstallResult{ID: s.ID}
	if err := requirePinnedCompiled(s); err != nil {
		return res, err
	}
	lock, err := lockScript(inst, s)
	if err != nil {
		return res, err
	}
	defer func() { _ = lock.Unlock() }()
	if sha == "" {
		rec, err := readRecord(inst.Root, s.ID)
		if err != nil || rec.PreviousSHA256 == "" {
			return res, fail.New(fail.Usage, "list "+retainedPath(inst.Root, s.ID)+" and pass --sha256", "no previous binary recorded for %s", s.ID)
		}
		sha = rec.PreviousSHA256
	}
	if !sha256Hex.MatchString(sha) {
		return res, fail.New(fail.Usage, "pass 64 lowercase hex digits", "--sha256 is not a sha256")
	}
	res.SHA256 = sha
	b, err := os.ReadFile(filepath.Join(retainedPath(inst.Root, s.ID), sha)) //nolint:gosec // G304: sha is validated hex
	if err != nil {
		return res, fail.New(fail.Usage, "see "+retainedPath(inst.Root, s.ID), "no retained binary %s for %s", short(sha), s.ID)
	}
	if digest(b) != sha {
		return res, fail.New(fail.Runtime, "the retained copy is corrupt; do not use it", "retained binary %s fails its own hash", short(sha))
	}
	if res.Previous, err = retainCurrent(inst, s, sha); err != nil {
		return res, err
	}
	var carry InstallRecord
	if old, err := os.ReadFile(filepath.Join(retainedPath(inst.Root, s.ID), sha+".json")); err == nil { //nolint:gosec // G304: validated hex
		_ = json.Unmarshal(old, &carry)
	}
	if err := commitBinary(inst, s, b, InstallRecord{
		ManifestSHA256: carry.ManifestSHA256, SourceHead: carry.SourceHead, InputsDigest: carry.InputsDigest,
		PreviousSHA256: res.Previous, Action: "rollback",
	}); err != nil {
		return res, err
	}
	return res, nil
}

func retainedPath(root, id string) string {
	return filepath.Join(root, filepath.FromSlash(BinDir), retainedDir, id)
}

// retainCurrent copies the installed binary (if any, and not already the
// target) into the retained dir, verifies the copy, prunes old ones, and
// returns its hash ("" when nothing was installed).
func retainCurrent(inst *config.Instance, s *Script, target string) (string, error) {
	bin := BinPath(inst.Root, s.ID)
	cur, err := os.ReadFile(bin) //nolint:gosec // G304: engine-owned cache file
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read installed %s: %w", s.ID, err)
	}
	h := digest(cur)
	if h == target {
		return h, nil
	}
	dir := retainedPath(inst.Root, s.ID)
	dst := filepath.Join(dir, h)
	if old, err := os.ReadFile(dst); err != nil || digest(old) != h { //nolint:gosec // G304: engine-owned
		if err := fsutil.WriteAtomic(dst, cur, 0o755); err != nil { //nolint:gosec // G306: an executable
			return "", fmt.Errorf("retain prior binary: %w", err)
		}
		if back, err := os.ReadFile(dst); err != nil || digest(back) != h { //nolint:gosec // G304: engine-owned
			return "", fail.New(fail.Runtime, "disk problem? nothing was replaced", "retained copy of %s failed verification", short(h))
		}
	}
	if rec, err := os.ReadFile(recordPath(inst.Root, s.ID)); err == nil { //nolint:gosec // G304: engine-owned
		_ = fsutil.WriteAtomic(dst+".json", rec, 0o600)
	}
	_ = os.Chtimes(dst, time.Now(), time.Now()) // newest = most recently displaced
	pruneRetained(dir, h)
	return h, nil
}

func pruneRetained(dir, keep string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type f struct {
		name string
		t    time.Time
	}
	var fs []f
	for _, e := range ents {
		if !sha256Hex.MatchString(e.Name()) || e.Name() == keep {
			continue
		}
		if fi, err := e.Info(); err == nil {
			fs = append(fs, f{e.Name(), fi.ModTime()})
		}
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].t.After(fs[j].t) })
	for i := retainKeep - 1; i < len(fs); i++ { // keep is also kept: retainKeep-1 others
		_ = os.Remove(filepath.Join(dir, fs[i].name))
		_ = os.Remove(filepath.Join(dir, fs[i].name+".json"))
	}
}

// commitBinary atomically replaces the binary, re-reads it, then writes the
// stamp and record. If the re-read mismatches, the displaced binary is put back.
func commitBinary(inst *config.Instance, s *Script, b []byte, rec InstallRecord) error {
	bin := BinPath(inst.Root, s.ID)
	want := digest(b)
	if err := fsutil.WriteAtomic(bin, b, 0o755); err != nil { //nolint:gosec // G306: an executable
		return fmt.Errorf("install %s: %w", s.ID, err)
	}
	got, err := os.ReadFile(bin) //nolint:gosec // G304: engine-owned
	if err != nil || !bytes.Equal(got, b) {
		if rec.PreviousSHA256 != "" {
			if old, e := os.ReadFile(filepath.Join(retainedPath(inst.Root, s.ID), rec.PreviousSHA256)); e == nil {
				_ = fsutil.WriteAtomic(bin, old, 0o755) //nolint:gosec // G306: an executable
			}
		}
		return fail.New(fail.Runtime, "prior binary was restored", "installed %s does not read back as %s", s.ID, short(want))
	}
	fi, err := os.Stat(bin)
	if err != nil {
		return fmt.Errorf("stat installed %s: %w", s.ID, err)
	}
	hash, err := SourceHash(inst, s)
	if err != nil {
		return err
	}
	rec.Schema, rec.ID, rec.SHA256, rec.Size, rec.MTimeNS = 1, s.ID, want, fi.Size(), fi.ModTime().UnixNano()
	rec.SourceHash, rec.At = hash, time.Now().UTC().Format(time.RFC3339)
	rb, err := json.MarshalIndent(rec, "", " ")
	if err != nil {
		return fmt.Errorf("marshal record: %w", err)
	}
	if err := fsutil.WriteAtomic(recordPath(inst.Root, s.ID), append(rb, '\n'), 0o600); err != nil {
		return err
	}
	return fsutil.WriteAtomic(bin+".hash", []byte(hash+"\n"), 0o600)
}
