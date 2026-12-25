package gates

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/scaffold"
)

// A repo-scope `gitleaks dir .` reads the whole working tree. In a busy
// repository some file always differs, so the whole-result cache never hits
// and every commit pays for a full scan (know: ~200 CPU seconds). gitleaks
// judges each file on its own, so the engine remembers which files a scan
// found clean under the current rules and gives gitleaks only the others
// (docs/spec/06-gates.md §8). Anything it does not fully understand (an
// unknown flag, a config that extends another file, a workdir) gets the
// plain whole-tree scan.
//
// Exit 0 does not prove that gitleaks read every file: it skips what it
// cannot open. So a scan is recorded only when gitleaks logged no problem,
// the rules stood still and the copies it read are still there. A skip that
// gitleaks does not log is bounded by a whole scan every wholeScanEvery.

const (
	gitleaksTool   = "gitleaks"
	gitleaksConfig = ".gitleaks.toml"
	gitleaksIgnore = ".gitleaksignore"
	cleanPrefix    = "gitleaks-clean-"
	mirrorPrefix   = "gitleaks-scan-"

	// maxMirrorBytes bounds the copies made for one incremental scan; past
	// it the whole tree is scanned in place.
	maxMirrorBytes = 64 << 20
	// settleTime is how old a file's last change must be before its stat may
	// stand in for its content: a rewrite within one timestamp tick would
	// otherwise look unchanged.
	settleTime = 2 * time.Second
	lockPoll   = 50 * time.Millisecond
	// maxTurn is about the longest one run holds a repository's lock, in gate
	// timeouts: an incremental scan that cannot be trusted, the wait for the
	// user's lock and the whole scan. With a wait of one timeout, every queued
	// run gave up when the first did, and each scanned the whole tree.
	maxTurn = 3
	// wholeScanEvery bounds how long a miss that left no trace can last.
	wholeScanEvery = 24 * time.Hour
)

// runTool runs a gate's tool: whole-tree gitleaks scans incrementally, one
// at a time and at low priority; every other tool directly.
func (r *Runner) runTool(ctx context.Context, g *Gate, argv []string) (string, []finding.Finding) {
	if g.Scope != ScopeRepo || !isTreeScan(g, argv) {
		return r.invoke(ctx, g, argv, child{})
	}
	if r.NoCache {
		return r.wholeScan(ctx, g, argv, nil)
	}
	scan, ok := r.newSecretScan(g, argv)
	if !ok {
		return r.wholeScan(ctx, g, argv, nil)
	}
	// Runs in one repository take turns: the next one finds this one's
	// results and scans only what changed since.
	lock := waitLock(ctx, r.Inst.Path(filepath.FromSlash(CacheDir), "gitleaks.lock"), maxTurn*g.timeout())
	defer func() { _ = lock.Unlock() }()
	if lock == nil {
		return r.wholeScan(ctx, g, argv, nil)
	}
	return scan.run(ctx)
}

func isTreeScan(g *Gate, argv []string) bool {
	return g.Parser == ParserGitleaks && len(argv) >= 3 && filepath.Base(argv[0]) == gitleaksTool && argv[1] == "dir" && argv[2] == "."
}

// wholeScan runs gitleaks over the tree in place. Only one runs at a time
// per user; a run that has waited for the gate's timeout goes ahead anyway,
// because a scan is never skipped. stderr, when set, receives gitleaks' log.
func (r *Runner) wholeScan(ctx context.Context, g *Gate, argv []string, stderr *bytes.Buffer) (string, []finding.Finding) {
	if path := cmp.Or(r.scanLock, userScanLock()); path != "" {
		lock := waitLock(ctx, path, g.timeout())
		defer func() { _ = lock.Unlock() }()
	}
	return r.invoke(ctx, g, argv, child{throttle: true, stderr: stderr})
}

// userScanLock is the lock whole scans share across the user's repositories,
// or "" when there is no user cache directory.
func userScanLock() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "strata", "gitleaks.lock")
}

// waitLock takes the lock at path, or returns nil (which is safe to unlock)
// when it is still held after limit, ctx ends, or locking fails.
func waitLock(ctx context.Context, path string, limit time.Duration) *fsutil.Lock {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		l, err := fsutil.TryLock(path)
		if err == nil {
			return l
		}
		if !errors.Is(err, fsutil.ErrLocked) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(lockPoll):
		}
	}
}

func (g *Gate) timeout() time.Duration {
	d, _ := config.ParseDuration(g.Timeout) // validated at load
	return d.D()
}

// lowPriority prefixes argv with nice where it is installed.
func lowPriority(argv []string) []string {
	p, err := exec.LookPath("nice")
	if err != nil {
		return argv
	}
	return append([]string{p, "-n", "10"}, argv...)
}

// boundedThreads caps a Go tool at a third of the CPUs, but at least four.
// A GOMAXPROCS set by the user wins.
func boundedThreads(env []string) []string {
	if os.Getenv("GOMAXPROCS") != "" {
		return env
	}
	return append(env, "GOMAXPROCS="+strconv.Itoa(max(4, runtime.NumCPU()/3)))
}

// digest identifies a file by its stat or by its content.
type digest [16]byte

// newDigest hashes fields in Go syntax: strings are quoted, so fields cannot
// run together, and integers keep every digit (%q would not).
func newDigest(kind string, fields ...any) digest {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%#v", kind, fields))
	return digest(sum[:16])
}

// cleanFiles are files a scan found clean: content digest by stat digest,
// and every content digest (some have no usable stat).
type cleanFiles struct {
	whole    time.Time // when the last whole scan began
	byStat   map[digest]digest
	contents map[digest]bool
}

func newCleanFiles(whole time.Time, n int) *cleanFiles {
	return &cleanFiles{whole: whole, byStat: make(map[digest]digest, n), contents: make(map[digest]bool, n)}
}

func (c *cleanFiles) add(stat, content digest) {
	c.contents[content] = true
	if stat != (digest{}) {
		c.byStat[stat] = content
	}
}

// due reports whether a whole scan is needed: there is no record, or its
// last whole scan is too old (or as far ahead, after a clock change). It may
// be a little ahead of now: a run that waited for the lock began before it.
func (c *cleanFiles) due(now time.Time) bool {
	return c == nil || now.Sub(c.whole).Abs() >= wholeScanEvery
}

// cleanMagic starts a record; the time of the last whole scan follows it.
var cleanMagic = newDigest("clean files", 2)

// encode writes a 32-byte header, then (stat, content) pairs; a zero stat
// marks a content that no stat stands for.
func (c *cleanFiles) encode() []byte {
	out := make([]byte, 32, 32+32*len(c.contents))
	copy(out, cleanMagic[:])
	binary.LittleEndian.PutUint64(out[16:], uint64(c.whole.UnixNano())) //nolint:gosec // G115: read back as int64
	paired := make(map[digest]bool, len(c.byStat))
	for s, d := range c.byStat {
		out = append(append(out, s[:]...), d[:]...)
		paired[d] = true
	}
	for d := range c.contents {
		if !paired[d] {
			out = append(append(out, make([]byte, 16)...), d[:]...)
		}
	}
	return out
}

func readCleanFiles(path string) *cleanFiles {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: cache file under the instance
	if err != nil || len(raw)%32 != 0 || !bytes.HasPrefix(raw, cleanMagic[:]) {
		return nil
	}
	whole := time.Unix(0, int64(binary.LittleEndian.Uint64(raw[16:]))) //nolint:gosec // G115: written from an int64
	raw = raw[32:]
	c := newCleanFiles(whole, len(raw)/32)
	for ; len(raw) > 0; raw = raw[32:] {
		c.add(digest(raw[:16]), digest(raw[16:32]))
	}
	return c
}

// secretScan is one incremental gitleaks run. The caller holds the
// repository's scan lock.
type secretScan struct {
	r      *Runner
	g      *Gate
	argv   []string
	config string // absolute path of the config gitleaks reads
	store  string // file name of the clean set for these rules
	rules  digest // state of the files behind the rules, see fileState
	start  time.Time
}

// newSecretScan prepares an incremental scan; ok is false when argv or the
// config is one whose result might not split by file.
func (r *Runner) newSecretScan(g *Gate, argv []string) (*secretScan, bool) {
	named, ok := gitleaksFlags(argv[3:])
	if !ok || g.Workdir != "" || os.Getenv("GITLEAKS_CONFIG") != "" || os.Getenv("GITLEAKS_CONFIG_TOML") != "" {
		return nil, false
	}
	bin, err := exec.LookPath(argv[0])
	if err != nil || !filepath.IsAbs(bin) {
		return nil, false
	}
	fi, err := os.Stat(bin)
	if err != nil {
		return nil, false
	}
	conf := cmp.Or(named, gitleaksConfig)
	if !filepath.IsAbs(conf) {
		conf = r.Inst.Path(conf)
	}
	ignorePath := r.Inst.Path(gitleaksIgnore)
	// Taken before the contents are read, so that a later change shows.
	state := newDigest("state", fileState(bin), fileState(conf), fileState(ignorePath))
	rules, err := os.ReadFile(conf) //nolint:gosec // G304: the gate's own gitleaks config
	if err != nil || !r.splittable(rules) {
		return nil, false
	}
	ignore, err := os.ReadFile(ignorePath) //nolint:gosec // G304: gitleaks' own ignore file
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, false
	}
	now := time.Now()
	if r.Now != nil {
		now = r.Now()
	}
	key := newDigest("rules", bin, fi.Size(), fi.ModTime().UnixNano(), argv, string(rules), string(ignore))
	return &secretScan{r: r, g: g, argv: argv, config: conf, store: cleanPrefix + hex.EncodeToString(key[:]), rules: state, start: now}, true
}

// fileState changes whenever the file at path, or the link there, is
// rewritten or replaced, also when its old content is then put back.
func fileState(path string) digest {
	var fields []any
	for _, stat := range []func(string) (os.FileInfo, error){os.Lstat, os.Stat} {
		fi, err := stat(path)
		if err != nil {
			fields = append(fields, "none")
			continue
		}
		fields = append(fields, fi.Size(), fi.ModTime().UnixNano(), corpus.ChangeNS(fi))
	}
	return newDigest("file", fields...)
}

// sameRules reports whether the rules stood still since s was prepared, so
// that gitleaks read the ones the record is named after.
func (s *secretScan) sameRules() bool {
	now, ok := s.r.newSecretScan(s.g, s.argv)
	return ok && now.store == s.store && now.rules == s.rules
}

var (
	ansiColor = regexp.MustCompile("\x1b\\[[0-9;]*m")
	// harmless matches the log lines of a scan that skipped nothing.
	harmless = regexp.MustCompile(`^\S+ (?:(?:TRC|DBG|INF) |WRN leaks found: \d+$)`)
)

// readAll reports whether gitleaks' log shows no trouble. Any line it does
// not know counts as trouble: the cost is a scan, not a missed secret.
func readAll(log []byte) bool {
	for line := range bytes.Lines(ansiColor.ReplaceAll(log, nil)) {
		if line = bytes.TrimSpace(line); len(line) > 0 && !harmless.Match(line) {
			return false
		}
	}
	return true
}

// gitleaksFlags returns the config file args name; ok is false on any flag
// not known to leave the per-file result alone.
func gitleaksFlags(args []string) (conf string, ok bool) {
	for i := 0; i < len(args); i++ {
		name, value, inline := strings.Cut(args[i], "=")
		switch name {
		case "--no-banner", "--redact":
			continue
		case "--config", "-c", "--report-format", "--report-path", "--exit-code", "--log-level":
		default:
			return "", false
		}
		if !inline {
			i++
			if i == len(args) {
				return "", false
			}
			value = args[i]
		}
		// A higher level would hide the warning about a skipped file.
		if name == "--log-level" && !slices.Contains([]string{"trace", "debug", "info", "warn"}, value) {
			return "", false
		}
		if name == "--config" || name == "-c" {
			conf = value
		}
	}
	return conf, true
}

// splittable reports whether a config is self-contained and keeps gitleaks
// out of strata's derived data, which the incremental scan never offers it.
func (r *Runner) splittable(raw []byte) bool {
	var c struct {
		Extend struct {
			Path string `toml:"path"`
			URL  string `toml:"url"`
		} `toml:"extend"`
	}
	return toml.Unmarshal(raw, &c) == nil && c.Extend.Path == "" && c.Extend.URL == "" &&
		strings.Contains(string(raw), scaffold.GitleaksAllowlist(r.Inst.Config.Paths))
}

func (s *secretScan) cachePath(name string) string {
	return s.r.Inst.Path(filepath.FromSlash(CacheDir), name)
}

func (s *secretScan) files() []diskFile {
	return walkTree(s.r.Inst.Root, "", derivedFor(s.r.Inst.Config.Paths))
}

// stat identifies f by path, size, mtime and ctime. On most filesystems (not
// exFAT) every rewrite moves the ctime, also one that restores the mtime
// (cp -p, touch -r). It is zero for
// a file changed too recently, or without a ctime, to be told apart.
func (s *secretScan) stat(f diskFile) digest {
	if f.ctime == 0 || s.start.Sub(time.Unix(0, f.ctime)) < settleTime {
		return digest{}
	}
	return newDigest("stat", s.r.Inst.Root, f.rel, f.size, f.mtime, f.ctime)
}

func (s *secretScan) read(f diskFile) ([]byte, digest, error) {
	raw, err := os.ReadFile(s.r.Inst.Path(filepath.FromSlash(f.rel)))
	if err != nil {
		return nil, digest{}, err //nolint:wrapcheck // the caller only tests it
	}
	sum := sha256.Sum256(raw)
	return raw, newDigest("content", f.rel, hex.EncodeToString(sum[:])), nil
}

func (s *secretScan) run(ctx context.Context) (string, []finding.Finding) {
	known := readCleanFiles(s.cachePath(s.store))
	if known.due(s.start) {
		known = s.mainCheckout(ctx)
	}
	if known.due(s.start) {
		return s.first(ctx)
	}
	mirror, err := s.newMirror()
	if err != nil {
		return s.r.wholeScan(ctx, s.g, s.argv, nil)
	}
	defer func() { _ = os.RemoveAll(mirror) }()
	clean, pending, err := s.collect(known, mirror)
	if err != nil {
		return s.first(ctx)
	}
	if len(pending) == 0 {
		s.save(clean)
		return StatusPass, nil
	}
	var log bytes.Buffer
	status, fs := s.r.invoke(ctx, s.g, s.mirrorArgv(), child{dir: mirror, throttle: true, stderr: &log})
	if status != StatusPass {
		return status, fs
	}
	if !readAll(log.Bytes()) || !intact(mirror, pending) || !s.sameRules() {
		return s.first(ctx) // this result cannot be trusted either
	}
	dirty := s.reported(fs)
	for _, p := range pending {
		if !dirty[p.rel] {
			clean.add(p.stat, p.content)
		}
	}
	s.save(clean)
	return status, fs
}

// scanned is a file given to gitleaks, identified as it was read.
type scanned struct {
	rel           string
	size          int64
	stat, content digest
}

// intact reports whether every copy is still in mirror after the scan. One
// that is gone (a cleared cache) may have gone before gitleaks read it.
func intact(mirror string, given []scanned) bool {
	for _, f := range given {
		fi, err := os.Lstat(filepath.Join(mirror, filepath.FromSlash(f.rel)))
		if err != nil || fi.Size() != f.size {
			return false
		}
	}
	return true
}

var errMirrorFull = errors.New("too much changed for an incremental scan")

// collect splits the tree into files known to be clean and files to scan,
// which it copies into mirror under the same relative path. The copy holds
// the very bytes that were hashed, so a file rewritten meanwhile cannot be
// recorded as clean. A file that cannot be read is one gitleaks cannot read.
func (s *secretScan) collect(known *cleanFiles, mirror string) (*cleanFiles, []scanned, error) {
	files := s.files()
	clean := newCleanFiles(known.whole, len(files))
	var pending []scanned
	var size int64
	for _, f := range files {
		stat := s.stat(f)
		if content, ok := known.byStat[stat]; ok {
			clean.add(stat, content)
			continue
		}
		if size+f.size > maxMirrorBytes {
			return nil, nil, errMirrorFull
		}
		raw, content, err := s.read(f)
		if err != nil {
			continue
		}
		if known.contents[content] {
			clean.add(stat, content)
			continue
		}
		size += int64(len(raw))
		if err := writeCopy(filepath.Join(mirror, filepath.FromSlash(f.rel)), raw); err != nil {
			return nil, nil, err
		}
		pending = append(pending, scanned{f.rel, int64(len(raw)), stat, content})
	}
	return clean, pending, nil
}

func writeCopy(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("mirror: %w", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return fmt.Errorf("mirror: %w", err)
	}
	return nil
}

// newMirror makes an empty directory in the cache, which gitleaks, git and
// the cache keys all skip, and removes any that a killed run left behind.
func (s *secretScan) newMirror() (string, error) {
	old, _ := filepath.Glob(s.cachePath(mirrorPrefix + "*"))
	for _, d := range old {
		_ = os.RemoveAll(d)
	}
	dir, err := os.MkdirTemp(s.cachePath(""), mirrorPrefix)
	if err != nil {
		return "", fmt.Errorf("mirror: %w", err)
	}
	return dir, nil
}

// mirrorArgv points the gate's command at the repository's config and
// ignore file, which gitleaks otherwise looks for in the directory it scans.
func (s *secretScan) mirrorArgv() []string {
	return append(slices.Clone(s.argv), "--config", s.config, "--gitleaks-ignore-path", s.r.Inst.Root)
}

// first scans the whole tree in place and records the clean files, unless
// gitleaks logged a problem or the rules changed meanwhile. Only a file with
// the same stat before the scan and after it was hashed counts: that is the
// content gitleaks read.
func (s *secretScan) first(ctx context.Context) (string, []finding.Finding) {
	before := s.files()
	var log bytes.Buffer
	status, fs := s.r.wholeScan(ctx, s.g, s.argv, &log)
	if status != StatusPass || !readAll(log.Bytes()) || !s.sameRules() {
		return status, fs
	}
	dirty := s.reported(fs)
	contents := make(map[diskFile]digest, len(before))
	for _, f := range before {
		if dirty[f.rel] || s.stat(f) == (digest{}) {
			continue
		}
		if _, content, err := s.read(f); err == nil {
			contents[f] = content
		}
	}
	clean := newCleanFiles(s.start, len(contents))
	for _, f := range s.files() {
		if content, ok := contents[f]; ok {
			clean.add(s.stat(f), content)
		}
	}
	s.save(clean)
	return status, fs
}

// reported lists the files with findings; they are scanned on every run.
func (s *secretScan) reported(fs []finding.Finding) map[string]bool {
	out := make(map[string]bool, len(fs))
	for _, f := range fs {
		out[s.r.normalize(s.g, f.File)] = true
	}
	return out
}

// save stores the clean set and drops those of other rules.
func (s *secretScan) save(c *cleanFiles) {
	old, _ := filepath.Glob(s.cachePath(cleanPrefix + "*"))
	for _, p := range old {
		if filepath.Base(p) != s.store {
			_ = os.Remove(p)
		}
	}
	_ = fsutil.WriteAtomic(s.cachePath(s.store), c.encode(), 0o600)
}

// mainCheckout reads the clean set of the main checkout, so that a new
// linked worktree does not start with a whole scan. Only its content
// digests can match here: a stat digest names its repository root.
func (s *secretScan) mainCheckout(ctx context.Context) *cleanFiles {
	out, err := git(ctx, s.r.Inst.Root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || len(out) != 1 {
		return nil
	}
	return readCleanFiles(filepath.Join(filepath.Dir(strings.TrimSpace(out[0])), filepath.FromSlash(CacheDir), s.store))
}
