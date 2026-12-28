package gates

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	flagConfig     = "--config"
	cleanPrefix    = "gitleaks-clean-"
	mirrorPrefix   = "gitleaks-scan-"

	// Each mirror holds at most this much, or one larger file alone.
	// A stat miss alone never spends the budget.
	maxMirrorBytes = 64 << 20
	// settleTime is how old a file's last change must be before its stat may
	// stand in for its content: a rewrite within one timestamp tick would
	// otherwise look unchanged.
	settleTime = 2 * time.Second
	lockPoll   = 50 * time.Millisecond
	// maxTurn is about the longest one run holds a repository's lock, in gate
	// timeouts: an incremental scan that cannot be trusted, the wait for the
	// user's lock and the whole scan. Each further batch can add one. With a
	// wait of one timeout, every queued run gave up when the first did, and
	// each scanned the whole tree.
	maxTurn = 3
	// wholeScanEvery bounds how long a miss that left no trace can last.
	wholeScanEvery = 24 * time.Hour
	// clockTick is more than a file's ctime can lag behind the clock.
	clockTick = 20 * time.Millisecond
)

// runTool runs a gate's tool: whole-tree gitleaks scans incrementally, one
// at a time and at low priority; every other tool directly.
func (r *Runner) runTool(ctx context.Context, g *Gate, argv []string) (string, []finding.Finding) {
	if g.Scope != ScopeRepo || !isTreeScan(g, argv) {
		return r.invoke(ctx, g, argv, child{})
	}
	scan, ok := r.newSecretScan(ctx, g, argv)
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
	binary.LittleEndian.PutUint64(out[16:], uint64(c.whole.UnixNano()))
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
	missed []string // files this run could not open
}

// Keep the expected digest outside the checkout. A checksum inside the
// record could be rewritten with it. One stamp per checkout binds the
// entire record (including its date) to the last successfully saved rules.
// Missing stamps, old formats and interrupted writes all cost a scan.
func (s *secretScan) stamp(root string) string {
	lock := cmp.Or(s.r.scanLock, userScanLock())
	if lock == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(lock), fmt.Sprintf("gitleaks-%x.sha256", sha256.Sum256([]byte(realPath(root)))))
}

func (s *secretScan) checksum(raw []byte) []byte {
	h := sha256.New()
	_, _ = io.WriteString(h, s.store)
	_, _ = h.Write(raw)
	return h.Sum(nil)
}

func (s *secretScan) readCleanFiles(root string) *cleanFiles {
	stamp, err := os.ReadFile(s.stamp(root))
	if err != nil || len(stamp) != sha256.Size {
		return nil
	}
	path := filepath.Join(root, filepath.FromSlash(CacheDir), s.store)
	raw, err := os.ReadFile(path) //nolint:gosec // G304: cache file under the instance
	if err != nil || len(raw)%32 != 0 || !bytes.HasPrefix(raw, cleanMagic[:]) || !bytes.Equal(stamp, s.checksum(raw)) {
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

// treeConfig is the config file of a whole-tree gitleaks scan; ok is false
// when the scan's result might not split by file, whatever the config says.
func (r *Runner) treeConfig(g *Gate, argv []string) (conf string, ok bool) {
	if g.Scope != ScopeRepo || !isTreeScan(g, argv) || g.Workdir != "" || os.Getenv("GITLEAKS_CONFIG") != "" || os.Getenv("GITLEAKS_CONFIG_TOML") != "" {
		return "", false
	}
	conf, ok = gitleaksFlags(argv[3:])
	conf = cmp.Or(conf, gitleaksConfig)
	if !filepath.IsAbs(conf) {
		conf = r.Inst.Path(conf)
	}
	return conf, ok
}

// refusal is a finding, the rules it was made under and the content of its
// file: zero when that could not be read after the scan. It is unsure when the
// file changed while the scan ran: the content may not be what gitleaks read.
type refusal struct {
	Finding        finding.Finding
	Rules, Content digest
	Unsure         bool `json:",omitempty"`
}

func (g *Gate) scansRepoForSecrets() bool {
	return g.Scope == ScopeRepo && g.Parser == ParserGitleaks
}

// scanRepo runs a repo-scope gitleaks gate without the whole-result cache. A
// hit there would bypass the clean record's checks and the daily refresh, and
// its key misses part of what gitleaks reads (.git, rules outside the
// repository, a file whose rights changed). Instead every finding is kept: the
// same content under the same rules is a secret again, and a scan that times
// out must not let it through. When such a finding blocks the request anyway,
// the scan ends by req.Deadline, so that it is reported.
func (r *Runner) scanRepo(ctx context.Context, g *Gate, req Request, argv []string) (string, []finding.Finding) {
	if r.NoCache {
		return r.runTool(ctx, g, argv)
	}
	rules := r.refusalRules(g, argv)
	name := newDigest("refusals", g.ID, g.Workdir)
	path := r.Inst.Path(filepath.FromSlash(CacheDir), "gitleaks-found-"+hex.EncodeToString(name[:]))
	before := map[string]found{}
	kept := readRefusals(path)
	for _, k := range kept {
		if k.Unsure && k.Rules == rules {
			r.foundIn(g, k.Finding, before)
		}
	}
	scanCtx := ctx
	if !req.Deadline.IsZero() && r.anyBlocks(g, req, r.refused(kept, rules, g, before)) {
		var cancel context.CancelFunc
		scanCtx, cancel = context.WithDeadline(ctx, req.Deadline)
		defer cancel()
	}
	start := time.Now()
	status, fs := r.runTool(scanCtx, g, argv)
	lockCtx := ctx
	if g.TimeoutBlocks { // ctx may have ended at Request.HookLimit
		lockCtx = context.WithoutCancel(ctx)
	}
	lock := waitLock(lockCtx, path+".lock", 5*time.Second)
	defer func() { _ = lock.Unlock() }()
	kept = readRefusals(path) // again: another run may have added to it
	seen := map[string]found{}
	now := r.refusals(kept, rules, g, fs, pastScan{status == StatusPass, start, before}, seen)
	if raw, err := json.Marshal(now); err == nil && !slices.Equal(now, kept) {
		_ = fsutil.WriteAtomic(path, raw, 0o600)
	}
	if status != StatusPass {
		fs = addNew(fs, r.refused(kept, rules, g, seen))
	}
	return status, fs
}

// anyBlocks reports whether one of the kept findings fs blocks the request: it
// is not in the baseline, nor in a file that another session changed last.
func (r *Runner) anyBlocks(g *Gate, req Request, fs []finding.Finding) bool {
	for i := range fs {
		fs[i].File = r.normalize(g, fs[i].File)
	}
	fs = addNew(nil, fs) // one finding can be kept with several contents
	g.label(fs)
	fs, _ = r.baseline(g, nil, fs, false)
	return slices.ContainsFunc(fs, func(f finding.Finding) bool {
		_, other := req.NotYours[f.File]
		return g.blocks(f) && !other
	})
}

// readRefusals reads the kept findings; none when the file is absent or broken.
func readRefusals(path string) []refusal {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: cache file under the instance
	if err != nil {
		return nil
	}
	var kept []refusal
	if json.Unmarshal(raw, &kept) != nil {
		return nil
	}
	return kept
}

// refused returns the kept findings that still hold.
func (r *Runner) refused(kept []refusal, rules digest, g *Gate, seen map[string]found) []finding.Finding {
	var fs []finding.Finding
	for _, k := range kept {
		if k.Rules != rules {
			continue
		}
		if in := r.foundIn(g, k.Finding, seen); !in.gone && (k.Content == in.content || k.Content == digest{}) {
			fs = append(fs, k.Finding)
		}
	}
	return fs
}

// pastScan is what refusals has to know about a scan.
type pastScan struct {
	completed bool
	start     time.Time
	before    map[string]found // contents of files read before it
}

// stood reports whether file held the content of now before the scan too and
// was not touched since: not rewritten and restored, nor closed to gitleaks.
func (p pastScan) stood(file string, now found) bool {
	was, ok := p.before[file]
	return ok && was.content != digest{} && was.content == now.content && now.ctime < p.start.UnixNano()
}

// unsure reports whether file changed since the scan began.
func (p pastScan) unsure(file string, now found) bool {
	return now.content != digest{} && now.ctime >= p.start.Add(-clockTick).UnixNano() && !p.stood(file, now)
}

// refusals adds fs, the findings of a scan, to kept. A completed scan settles
// the findings whose content is not known, unless their file is away, and the
// unsure ones whose file held the same content before the scan and after it.
func (r *Runner) refusals(kept []refusal, rules digest, g *Gate, fs []finding.Finding, scan pastScan, seen map[string]found) []refusal {
	now := slices.DeleteFunc(slices.Clone(kept), func(k refusal) bool {
		if !scan.completed || k.Rules != rules {
			return false
		}
		in := r.foundIn(g, k.Finding, seen)
		return k.Content == digest{} && !in.gone || k.Unsure && k.Content == in.content && scan.stood(k.Finding.File, in)
	})
	known := make(map[refusal]bool, len(now))
	for _, k := range now {
		known[k] = true
	}
	for _, f := range fs {
		if f.File == "" { // about the run, not a secret
			continue
		}
		in := r.foundIn(g, f, seen)
		k := refusal{Finding: f, Rules: rules, Content: in.content}
		if known[k] {
			continue
		}
		k.Unsure = scan.unsure(f.File, in)
		if !known[k] {
			known[k] = true
			now = append(now, k)
		}
	}
	return now
}

// found is the content of a reported file, zero if it cannot be read.
type found struct {
	content digest
	ctime   int64 // taken after content was read; 0 when not known
	gone    bool
}

// foundIn is the content now of the file that f is in, hashed once per run.
func (r *Runner) foundIn(g *Gate, f finding.Finding, seen map[string]found) found {
	in, ok := seen[f.File]
	if !ok {
		in = r.contentOf(g, f.File)
		seen[f.File] = in
	}
	return in
}

// contentOf reads a file gitleaks reported. It names files relative to its
// workdir, and one inside an archive as archive!file.
func (r *Runner) contentOf(g *Gate, file string) found {
	names := []string{r.normalize(g, file)}
	if g.Workdir != "" && !filepath.IsAbs(file) {
		names = slices.Insert(names, 0, filepath.ToSlash(filepath.Join(g.Workdir, file)))
	}
	for _, name := range names {
		for i := len(name); i > 0; i = strings.LastIndex(name[:i], "!") {
			content, err := hashFileAt(r.Inst.Root, name[:i], io.Discard)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			in := found{content: content}
			if fi, err := os.Lstat(r.Inst.Path(filepath.FromSlash(name[:i]))); err == nil {
				in.ctime = corpus.ChangeNS(fi)
			}
			return in
		}
	}
	return found{gone: true}
}

// refusalRules changes with gitleaks, its argv and the rules it is given, so
// that an allowlisted finding is not repeated.
func (r *Runner) refusalRules(g *Gate, argv []string) digest {
	names := slices.Concat([]string{gitleaksConfig, gitleaksIgnore, os.Getenv("GITLEAKS_CONFIG")}, g.ConfigFiles, argv[1:])
	fields := make([]any, 0, len(names)+5)
	fields = append(fields, argv, os.Getenv("GITLEAKS_CONFIG_TOML"))
	if bin, err := exec.LookPath(argv[0]); err == nil {
		if fi, err := os.Stat(bin); err == nil {
			fields = append(fields, bin, fi.Size(), fi.ModTime().UnixNano())
		}
	}
	for _, name := range names {
		if _, value, ok := strings.Cut(name, "="); ok {
			name = value
		}
		if !filepath.IsAbs(name) {
			name = r.Inst.Path(filepath.FromSlash(g.Workdir), filepath.FromSlash(name))
		}
		var raw []byte
		// A name such as /dev/stdout would wait for input.
		if fi, err := os.Stat(name); err == nil && fi.Mode().IsRegular() { //nolint:gosec // G703: the gate's own argv and config files
			raw, _ = os.ReadFile(name) //nolint:gosec // G304: the gate's own config files
		}
		fields = append(fields, string(raw))
	}
	return newDigest("refusal rules", fields...)
}

// newSecretScan prepares an incremental scan; ok is false when the scan does
// not split by file or gitleaks cannot be identified.
func (r *Runner) newSecretScan(ctx context.Context, g *Gate, argv []string) (*secretScan, bool) {
	conf, ok := r.treeConfig(g, argv)
	if r.NoCache || !ok {
		return nil, false
	}
	bin, err := exec.LookPath(argv[0])
	if err != nil || !filepath.IsAbs(bin) {
		return nil, false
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
	tool, ok := r.gitleaksIdentity(ctx, g, bin)
	if !ok {
		return nil, false
	}
	key := newDigest("rules", tool, argv, string(rules), string(ignore))
	return &secretScan{r: r, g: g, argv: argv, config: conf, store: cleanPrefix + hex.EncodeToString(key[:]), rules: state, start: now}, true
}

// A version manager can leave the wrapper unchanged. Conversely a
// replacement binary may report the same version and keep its mtime.
func (r *Runner) gitleaksIdentity(ctx context.Context, g *Gate, bin string) (digest, bool) {
	fi, err := os.Stat(bin)
	if err != nil {
		return digest{}, false
	}
	probe, cancel := context.WithTimeout(ctx, g.timeout())
	defer cancel()
	cmd := gateCommand(probe, []string{bin, "version"})
	cmd.Dir = r.Inst.Root
	version, err := cmd.Output()
	if err != nil || len(bytes.TrimSpace(version)) == 0 {
		return digest{}, false
	}
	resolved := realPath(bin)
	executable, err := hashFileAt(filepath.Dir(resolved), filepath.Base(resolved), io.Discard)
	if err != nil {
		return digest{}, false
	}
	return newDigest("tool", bin, fi.Size(), fi.ModTime().UnixNano(), executable, string(version)), true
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
func (s *secretScan) sameRules(ctx context.Context) bool {
	now, ok := s.r.newSecretScan(ctx, s.g, s.argv)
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
		case flagConfig, "-c", "--report-format", "--report-path", "--exit-code", "--log-level":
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
		if name == flagConfig || name == "-c" {
			conf = value
		}
	}
	return conf, true
}

// splittable reports whether a config is self-contained and keeps gitleaks
// out of what the incremental scan never offers it: strata's derived data,
// and .git, which only gitleaks' default allowlist skips. gitleaks ignores
// the case of keys and splits quoted ones at a dot, so any spelling but the
// usual one gets a whole scan.
func (r *Runner) splittable(raw []byte) bool {
	var conf map[string]any
	if toml.Unmarshal(raw, &conf) != nil {
		return false
	}
	for k := range conf {
		if k != "extend" && (strings.EqualFold(k, "extend") || strings.Contains(k, ".")) {
			return false
		}
	}
	extend, _ := conf["extend"].(map[string]any)
	for k := range extend {
		if k != "useDefault" && k != "disabledRules" {
			return false
		}
	}
	return extend["useDefault"] == true && strings.Contains(string(raw), scaffold.GitleaksAllowlist(r.Inst.Config.Paths))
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

var (
	// errUnreadable marks a scan input that is gone or closed to this user.
	errUnreadable = errors.New("unreadable scan input")
	errNotRegular = errors.New("scan input is not a regular file")
)

// hashFileAt streams the file at rel under root to dst and returns the
// digest of the bytes written, however large the file.
func hashFileAt(root, rel string, dst io.Writer) (digest, error) {
	// Opening a FIFO would wait for a writer.
	if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err == nil && !fi.Mode().IsRegular() {
		return digest{}, errNotRegular
	}
	f, err := os.OpenInRoot(root, filepath.FromSlash(rel))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return digest{}, fmt.Errorf("%w: %w", errUnreadable, err)
	}
	if err != nil {
		return digest{}, fmt.Errorf("open scan input: %w", err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(h, dst), f); err != nil {
		return digest{}, fmt.Errorf("hash scan input: %w", err)
	}
	return newDigest("content", rel, hex.EncodeToString(h.Sum(nil))), nil
}

func (s *secretScan) run(ctx context.Context) (string, []finding.Finding) {
	known := s.readCleanFiles(s.r.Inst.Root)
	if known == nil {
		// Only a new worktree may borrow. A local record that failed
		// verification must get a whole scan.
		if _, err := os.Lstat(s.cachePath(s.store)); errors.Is(err, os.ErrNotExist) {
			known = s.mainCheckout(ctx)
		}
	}
	if known.due(s.start) {
		return s.first(ctx, nil)
	}
	clean, pending, complete := s.collect(ctx, known)
	status := StatusPass
	var all []finding.Finding
	for len(pending) > 0 && ctx.Err() == nil {
		n, size := 1, pending[0].size
		for n < len(pending) && pending[n].size <= maxMirrorBytes-size {
			size += pending[n].size
			n++
		}
		st, fs, ok := s.batch(ctx, clean, pending[:n])
		all = addNew(all, fs)
		if !ok {
			return s.first(ctx, all)
		}
		// A batch that timed out or failed does not hide what is in the next.
		status = worseStatus(status, st)
		pending = pending[n:]
	}
	if status != StatusPass {
		return status, all
	}
	if !complete || len(pending) > 0 || s.missedBack() || !s.sameRules(ctx) {
		return s.first(ctx, all)
	}
	s.save(clean)
	return StatusPass, all
}

// batch scans copies of files and adds the clean ones to clean. It removes
// the copies before another batch or a whole-tree fallback. A failed tool
// run propagates its status. After a suspect copy or log ok is false: the
// findings stand, but the caller has to scan in place.
func (s *secretScan) batch(ctx context.Context, clean *cleanFiles, files []scanned) (status string, fs []finding.Finding, ok bool) {
	mirror, err := s.newMirror()
	if err != nil {
		return "", nil, false
	}
	defer func() { _ = os.RemoveAll(mirror) }()
	root, err := os.OpenRoot(mirror)
	if err != nil {
		return "", nil, false
	}
	defer func() { _ = root.Close() }()
	given := make([]scanned, 0, len(files))
	for _, f := range files {
		f, err := s.copyFile(root, f)
		if errors.Is(err, errUnreadable) {
			s.missed = append(s.missed, f.rel)
			continue
		}
		if err != nil {
			return "", nil, false
		}
		given = append(given, f)
	}
	var log bytes.Buffer
	status, fs = s.r.invoke(ctx, s.g, s.mirrorArgv(), child{dir: mirror, throttle: true, stderr: &log})
	if status != StatusPass {
		return status, fs, true
	}
	if !readAll(log.Bytes()) || !intact(mirror, given) {
		return status, fs, false
	}
	dirty := s.reported(fs)
	for _, f := range given {
		if !dirty[f.rel] {
			clean.add(f.stat, f.content)
		}
	}
	return status, fs, true
}

type scanned struct {
	rel           string
	size          int64
	stat, content digest
}

// intact reports whether every copy still holds the bytes it was given, also
// after a same-size edit in the cache.
func intact(mirror string, given []scanned) bool {
	for _, f := range given {
		if got, err := hashFileAt(mirror, f.rel, io.Discard); err != nil || got != f.content {
			return false
		}
	}
	return true
}

// collect compares content before sizing batches. A touched file, however
// large, costs a hash but no copy or gitleaks scan. A file that is gone or
// closed to this user is one gitleaks cannot read either: it stays off the
// record, so every run tries it again, and it must not cost a whole scan that
// could time out. After any other error complete is false.
func (s *secretScan) collect(ctx context.Context, known *cleanFiles) (clean *cleanFiles, pending []scanned, complete bool) {
	files := s.files()
	clean, complete = newCleanFiles(known.whole, len(files)), true
	for _, f := range files {
		if ctx.Err() != nil {
			return clean, nil, false
		}
		stat := s.stat(f)
		if content, ok := known.byStat[stat]; ok {
			clean.add(stat, content)
			continue
		}
		content, err := hashFileAt(s.r.Inst.Root, f.rel, io.Discard)
		switch {
		case errors.Is(err, errUnreadable):
			s.missed = append(s.missed, f.rel)
		case err != nil:
			complete = false
		case known.contents[content]:
			clean.add(stat, content)
		default:
			pending = append(pending, scanned{f.rel, f.size, stat, content})
		}
	}
	return clean, pending, complete
}

// missedBack reports whether a file this run could not open can be read after
// all, for example one that was moved away for a moment.
func (s *secretScan) missedBack() bool {
	return slices.ContainsFunc(s.missed, func(rel string) bool {
		_, err := hashFileAt(s.r.Inst.Root, rel, io.Discard)
		return !errors.Is(err, errUnreadable)
	})
}

// copyFile gives gitleaks f as it is now and returns what it gave. When f
// changed since it was hashed, the copy's own bytes are what the scan vouches
// for, and the stat from before the change stands for nothing.
func (s *secretScan) copyFile(mirror *os.Root, f scanned) (scanned, error) {
	rel := filepath.FromSlash(f.rel)
	if err := mirror.MkdirAll(filepath.Dir(rel), 0o700); err != nil {
		return f, fmt.Errorf("mirror: %w", err)
	}
	dst, err := mirror.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return f, fmt.Errorf("mirror: %w", err)
	}
	got, err := hashFileAt(s.r.Inst.Root, f.rel, dst)
	if err = errors.Join(err, dst.Close()); err != nil {
		// An empty copy could still match a rule on the file's name.
		return f, errors.Join(err, mirror.Remove(rel))
	}
	if got != f.content {
		f.stat, f.content = digest{}, got
	}
	return f, nil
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
	return append(slices.Clone(s.argv), flagConfig, s.config, "--gitleaks-ignore-path", s.r.Inst.Root)
}

// first scans the whole tree in place and records the clean files, unless
// gitleaks logged a problem or the rules changed meanwhile. Only a file with
// the same stat before the scan and after it was hashed counts: that is the
// content gitleaks read. found is what batches of this run already reported:
// only a whole scan that can be trusted overrules it.
func (s *secretScan) first(ctx context.Context, found []finding.Finding) (string, []finding.Finding) {
	before := s.files()
	var log bytes.Buffer
	status, fs := s.r.wholeScan(ctx, s.g, s.argv, &log)
	if status != StatusPass || !readAll(log.Bytes()) || !s.sameRules(ctx) {
		return status, addNew(fs, found)
	}
	dirty := s.reported(fs)
	for rel := range dirty {
		if !slices.ContainsFunc(before, func(f diskFile) bool { return f.rel == rel }) {
			return status, fs // gitleaks reads files that the walk does not offer
		}
	}
	contents := make(map[diskFile]digest, len(before))
	for _, f := range before {
		if dirty[f.rel] || s.stat(f) == (digest{}) {
			continue
		}
		if content, err := hashFileAt(s.r.Inst.Root, f.rel, io.Discard); err == nil {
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
	raw := c.encode()
	if stamp := s.stamp(s.r.Inst.Root); stamp != "" && fsutil.WriteAtomic(s.cachePath(s.store), raw, 0o600) == nil {
		_ = fsutil.WriteAtomic(stamp, s.checksum(raw), 0o600)
	}
}

// mainCheckout reads the clean set of the main checkout, so that a new
// linked worktree does not start with a whole scan. Only its content
// digests can match here: a stat digest names its repository root.
func (s *secretScan) mainCheckout(ctx context.Context) *cleanFiles {
	out, err := git(ctx, s.r.Inst.Root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || len(out) != 1 {
		return nil
	}
	return s.readCleanFiles(filepath.Dir(strings.TrimSpace(out[0])))
}
