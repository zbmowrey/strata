package gates

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/zbmowrey/strata/engine/internal/config"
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
)

// runTool runs a gate's tool: whole-tree gitleaks scans incrementally, one
// at a time and at low priority; every other tool directly.
func (r *Runner) runTool(ctx context.Context, g *Gate, argv []string) (string, []finding.Finding) {
	if g.Scope != ScopeRepo || !isTreeScan(g, argv) {
		return r.invoke(ctx, g, argv, child{})
	}
	if r.NoCache {
		return r.wholeScan(ctx, g, argv)
	}
	scan, ok := r.newSecretScan(g, argv)
	if !ok {
		return r.wholeScan(ctx, g, argv)
	}
	// Runs in one repository take turns: the next one finds this one's
	// results and scans only what changed since.
	lock := waitLock(ctx, r.Inst.Path(filepath.FromSlash(CacheDir), "gitleaks.lock"), g.timeout())
	defer func() { _ = lock.Unlock() }()
	if lock == nil {
		return r.wholeScan(ctx, g, argv)
	}
	return scan.run(ctx)
}

func isTreeScan(g *Gate, argv []string) bool {
	return g.Parser == ParserGitleaks && len(argv) >= 3 && filepath.Base(argv[0]) == gitleaksTool && argv[1] == "dir" && argv[2] == "."
}

// wholeScan runs gitleaks over the tree in place. Only one runs at a time
// per user; a run that has waited for the gate's timeout goes ahead anyway,
// because a scan is never skipped.
func (r *Runner) wholeScan(ctx context.Context, g *Gate, argv []string) (string, []finding.Finding) {
	if dir, err := os.UserCacheDir(); err == nil {
		lock := waitLock(ctx, filepath.Join(dir, "strata", "gitleaks.lock"), g.timeout())
		defer func() { _ = lock.Unlock() }()
	}
	return r.invoke(ctx, g, argv, child{throttle: true})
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
	byStat   map[digest]digest
	contents map[digest]bool
}

func newCleanFiles(n int) *cleanFiles {
	return &cleanFiles{byStat: make(map[digest]digest, n), contents: make(map[digest]bool, n)}
}

func (c *cleanFiles) add(stat, content digest) {
	c.contents[content] = true
	if stat != (digest{}) {
		c.byStat[stat] = content
	}
}

// encode writes (stat, content) pairs; a zero stat marks a content that no
// stat stands for.
func (c *cleanFiles) encode() []byte {
	out := make([]byte, 0, 32*len(c.contents))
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
	if err != nil || len(raw)%32 != 0 {
		return nil
	}
	c := newCleanFiles(len(raw) / 32)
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
	rules, err := os.ReadFile(conf) //nolint:gosec // G304: the gate's own gitleaks config
	if err != nil || !r.splittable(rules) {
		return nil, false
	}
	ignore, err := os.ReadFile(r.Inst.Path(gitleaksIgnore))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, false
	}
	now := time.Now()
	if r.Now != nil {
		now = r.Now()
	}
	key := newDigest("rules", bin, fi.Size(), fi.ModTime().UnixNano(), argv, string(rules), string(ignore))
	return &secretScan{r: r, g: g, argv: argv, config: conf, store: cleanPrefix + hex.EncodeToString(key[:]), start: now}, true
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

// stat identifies f by path, size, mtime and ctime. Every rewrite moves the
// ctime, also one that restores the mtime (cp -p, touch -r). It is zero for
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
	if known == nil {
		known = s.mainCheckout(ctx)
	}
	if known == nil {
		return s.first(ctx)
	}
	mirror, err := s.newMirror()
	if err != nil {
		return s.r.wholeScan(ctx, s.g, s.argv)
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
	status, fs := s.r.invoke(ctx, s.g, s.mirrorArgv(), child{dir: mirror, throttle: true})
	if status != StatusPass {
		return status, fs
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
	stat, content digest
}

var errMirrorFull = errors.New("too much changed for an incremental scan")

// collect splits the tree into files known to be clean and files to scan,
// which it copies into mirror under the same relative path. The copy holds
// the very bytes that were hashed, so a file rewritten meanwhile cannot be
// recorded as clean. A file that cannot be read is one gitleaks cannot read.
func (s *secretScan) collect(known *cleanFiles, mirror string) (*cleanFiles, []scanned, error) {
	files := s.files()
	clean := newCleanFiles(len(files))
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
		pending = append(pending, scanned{f.rel, stat, content})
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

// first scans the whole tree in place and records the clean files. Only a
// file with the same stat before the scan and after it was hashed counts:
// that is the content gitleaks read.
func (s *secretScan) first(ctx context.Context) (string, []finding.Finding) {
	before := s.files()
	status, fs := s.r.wholeScan(ctx, s.g, s.argv)
	if status != StatusPass {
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
	clean := newCleanFiles(len(contents))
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
