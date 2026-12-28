package gates

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/zbmowrey/strata/engine/internal/finding"
)

// A commit records the index, not the working tree. gitleaks reads files, so
// at the commit stage a `gitleaks dir .` gate also gets the staged content: a
// secret that was staged and then cleaned, deleted or moved in the working
// tree is refused like any other. Content the tree scan has already found
// clean at the same path is not scanned again, so an ordinary commit starts
// no second gitleaks.

const (
	// stagedPrefix names the copies, which lie in the temporary directory: the
	// tree scan of this or another run must not come across them.
	stagedPrefix = "strata-staged-"
	// staleMirror is the age at which a copy left by a killed run is removed;
	// a younger one may belong to a commit running now.
	staleMirror = time.Hour
	gitlinkMode = "160000"
)

// stagedFile is one path the commit adds or changes.
type stagedFile struct {
	rel string // relative to the Strata root
	oid string
}

// scansStaged reports whether g gets the staged content besides the tree. A
// gate that runs once per module, each with rules of its own, does not.
func (g *Gate) scansStaged(req Request) bool {
	return req.Stage == StageCommit && g.Module == "" && g.Scope == ScopeRepo && isTreeScan(g, g.stagedArgv(req))
}

func (g *Gate) stagedArgv(req Request) []string {
	return Argv(g.command(req), g.Targets(nil))
}

// stagedFiles lists the staged files under the Strata root, or none when no
// one of them makes g run. Unlike Files it reads only the index: a file that
// is gone from the working tree is still committed.
func (r *Runner) stagedFiles(ctx context.Context, g *Gate, req Request) ([]stagedFile, error) {
	top := gitTop(r.Inst.Root)
	if !g.scansStaged(req) || (top == "" && os.Getenv("GIT_DIR") == "") {
		return nil, nil // the second: explicit paths outside a git repository
	}
	// Without rename detection a renamed file is an added one, and each
	// record is ":<old mode> <new mode> <old id> <new id> <status>", path.
	out, err := nulFields(r.stagedGit(ctx, "diff", "--cached", "--raw", "-z", "--no-abbrev", "--no-renames", "--relative", fileDiffFilter))
	if err != nil {
		return nil, err
	}
	var files []stagedFile
	var names []string
	for rec := range slices.Chunk(out, 2) {
		meta := strings.Fields(rec[0])
		if len(rec) != 2 || len(meta) != 5 || !filepath.IsLocal(rec[1]) {
			return nil, fmt.Errorf("git diff --raw: unexpected record %q", rec)
		}
		if meta[1] != gitlinkMode {
			files, names = append(files, stagedFile{rec[1], meta[3]}), append(names, rec[1])
		}
	}
	if len(g.Select(names)) == 0 {
		return nil, nil
	}
	return files, nil
}

// gitTop is the nearest directory at or above root that holds .git, or "".
func gitTop(root string) string {
	for dir := root; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		if dir == filepath.Dir(dir) {
			return ""
		}
	}
}

// stagedGit prepares a git command in the Strata root. A hook in a linked
// worktree gets GIT_DIR, with which git takes its own directory for the top
// of the work tree: wrong when the Strata root lies below it.
func (r *Runner) stagedGit(ctx context.Context, args ...string) *exec.Cmd {
	root := r.Inst.Root
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root, "--no-replace-objects"}, args...)...) //nolint:gosec // G204: fixed git subcommands
	if top := gitTop(root); top != "" && top != root && os.Getenv("GIT_DIR") != "" && os.Getenv("GIT_WORK_TREE") == "" {
		cmd.Env = append(os.Environ(), "GIT_WORK_TREE="+top)
	}
	return cmd
}

// scanStaged runs g over the staged content and returns the findings its
// baseline does not hold. It fails closed: content that could not be read,
// copied or scanned is a blocking finding.
func (r *Runner) scanStaged(ctx context.Context, g *Gate, req Request, files []stagedFile) (string, []finding.Finding) {
	// An interrupt must not leave the copies behind.
	ctx, resume := holdInterrupts(ctx)
	defer resume()
	argv := g.stagedArgv(req)
	s := &stagedScan{r: r, g: g, toolRun: mirroredRun(argv, realPath(r.Inst.Path(filepath.FromSlash(g.Workdir)))), known: map[digest]bool{}}
	if scan, ok := r.newSecretScan(ctx, g, argv); ok {
		if clean := scan.readCleanFiles(r.Inst.Root); !clean.due(scan.start) {
			s.known = clean.contents
		}
	}
	files = slices.DeleteFunc(slices.Clone(files), func(f stagedFile) bool {
		in, ok := strings.CutPrefix(f.rel, g.Workdir+"/")
		if g.Workdir == "" {
			in, ok = f.rel, true
		}
		return !ok || s.own[filepath.Join(s.base, filepath.FromSlash(in))]
	})
	status := StatusCached
	var all []finding.Finding
	for len(files) > 0 {
		st, fs, rest, err := s.round(ctx, files)
		if err != nil {
			return StatusError, append(all, stagedError(err))
		}
		status, all, files = worseStatus(status, st), append(all, fs...), rest
	}
	return status, all
}

// holdInterrupts ends the returned context on a signal that would end the
// process; resume then ends it, once the caller has cleaned up.
func holdInterrupts(ctx context.Context) (held context.Context, resume func()) {
	fatal := slices.DeleteFunc([]os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}, signal.Ignored)
	held, cancel := context.WithCancel(ctx)
	caught := make(chan os.Signal, 1)
	signal.Notify(caught, fatal...)
	var got os.Signal
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case got = <-caught:
			cancel()
		case <-held.Done():
		}
	}()
	return held, func() {
		cancel()
		<-done
		signal.Stop(caught)
		select {
		case got = <-caught: // it came after the scan
		default:
		}
		if p, err := os.FindProcess(os.Getpid()); err == nil && got != nil {
			_ = p.Signal(got)
		}
	}
}

func stagedError(err error) finding.Finding {
	return finding.Finding{
		Rule: ruleCrashed, Severity: finding.Error, Message: "the staged content was not scanned for secrets: " + err.Error(),
		FixHint: "fix the error and commit again; `strata check --staged --gate <id>` repeats the check",
	}
}

type stagedScan struct {
	r *Runner
	g *Gate
	toolRun
	known map[digest]bool // content the tree scan found clean, by path
}

// mirror is a private directory: the copies of one round under tree, and
// rewritten configs beside it.
type mirror struct {
	dir   string
	tree  *os.Root        // reaches paths that are too long once dir precedes them
	made  map[string]bool // directories made under tree, by their exact name
	given []scanned
}

func (m *mirror) remove() {
	if m != nil {
		_ = m.tree.Close()
		_ = os.RemoveAll(m.dir)
	}
}

// round copies files into a mirror and scans it. It returns the files that
// clash with another one there (names that differ only in case, on a file
// system that ignores it); they need a round of their own.
func (s *stagedScan) round(ctx context.Context, files []stagedFile) (status string, fs []finding.Finding, rest []stagedFile, err error) {
	var m *mirror
	defer func() { m.remove() }()
	err = s.r.eachBlob(ctx, files, func(f stagedFile, raw []byte) error {
		sum := sha256.Sum256(raw)
		if s.known[newDigest("content", f.rel, hex.EncodeToString(sum[:]))] {
			return nil
		}
		if m == nil {
			var err error
			if m, err = s.r.newMirror(); err != nil {
				return err
			}
		}
		err := m.add(f.rel, raw)
		if errors.Is(err, os.ErrExist) {
			rest = append(rest, f)
			return nil
		}
		return err
	})
	if err != nil || m == nil {
		return StatusCached, nil, nil, err
	}
	status, fs, err = s.scan(ctx, m)
	return status, fs, rest, err
}

// newMirror makes an empty mirror and removes old ones a killed run left.
func (r *Runner) newMirror() (*mirror, error) {
	tmp, err := filepath.Abs(cmp.Or(r.tmp, os.TempDir()))
	if err != nil {
		return nil, fmt.Errorf("mirror: %w", err)
	}
	old, _ := filepath.Glob(filepath.Join(tmp, stagedPrefix+"*"))
	for _, d := range old {
		if fi, err := os.Lstat(d); err == nil && time.Since(fi.ModTime()) > staleMirror {
			_ = os.RemoveAll(d)
		}
	}
	dir, err := os.MkdirTemp(tmp, stagedPrefix)
	if err != nil {
		return nil, fmt.Errorf("mirror: %w", err)
	}
	tree := filepath.Join(dir, "tree")
	if err = os.Mkdir(tree, 0o700); err == nil {
		var root *os.Root
		if root, err = os.OpenRoot(tree); err == nil {
			return &mirror{dir: dir, tree: root, made: map[string]bool{".": true}}, nil
		}
	}
	_ = os.RemoveAll(dir)
	return nil, fmt.Errorf("mirror: %w", err)
}

// add writes raw at rel. The error is os.ErrExist when the name, or that of a
// directory above it, is taken by one that is spelled differently.
func (m *mirror) add(rel string, raw []byte) error {
	if err := m.mkdir(path.Dir(rel)); err != nil {
		return err
	}
	out, err := m.tree.OpenFile(filepath.FromSlash(rel), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("mirror: %w", err)
	}
	_, err = out.Write(raw)
	if err = errors.Join(err, out.Close()); err != nil {
		return fmt.Errorf("mirror: %w", err)
	}
	m.given = append(m.given, scanned{rel: rel, size: int64(len(raw))})
	return nil
}

func (m *mirror) mkdir(rel string) error {
	if m.made[rel] {
		return nil
	}
	if err := m.mkdir(path.Dir(rel)); err != nil {
		return err
	}
	if err := m.tree.Mkdir(filepath.FromSlash(rel), 0o700); err != nil {
		return fmt.Errorf("mirror: %w", err)
	}
	m.made[rel] = true
	return nil
}

// intact reports whether every copy is still there after the scan.
func (m *mirror) intact() bool {
	return !slices.ContainsFunc(m.given, func(f scanned) bool {
		fi, err := m.tree.Lstat(filepath.FromSlash(f.rel))
		return err != nil || fi.Size() != f.size
	})
}

// scan runs the gate's command in m. Fingerprints for the baseline come from
// the staged text, which the working tree may no longer hold.
func (s *stagedScan) scan(ctx context.Context, m *mirror) (string, []finding.Finding, error) {
	argv, err := m.argv(s.toolRun)
	if err != nil {
		return "", nil, err
	}
	dir := filepath.Join(m.tree.Name(), filepath.FromSlash(s.g.Workdir))
	// gitleaks reads this one also when a flag names another. It scans no links.
	_ = os.Symlink(filepath.Join(s.base, gitleaksIgnore), filepath.Join(dir, gitleaksIgnore))
	var log bytes.Buffer
	status, fs := s.r.invoke(ctx, s.g, argv, child{dir: dir, throttle: true, stderr: &log})
	for i := range fs {
		if fs[i].File != "" {
			fs[i].File = path.Join(s.g.Workdir, filepath.ToSlash(fs[i].File))
		}
	}
	if status != StatusPass {
		return status, fs, nil
	}
	if line := unread(log.Bytes()); line != "" {
		return "", nil, fmt.Errorf("gitleaks reported: %s", line)
	}
	if !m.intact() {
		return "", nil, errors.New("a copy vanished during the scan")
	}
	if s.g.Baseline != "" {
		if b, err := LoadBaseline(s.r.Inst.Path(filepath.FromSlash(s.g.Baseline)), s.g.ID); err == nil {
			fs, _, _ = b.apply(fs, NewFingerprinter(m.tree.Name()), func(string) bool { return false })
		} else {
			s.g.markFailed()
		}
	}
	return status, fs, nil
}

var (
	// notRead matches gitleaks' messages about a file or directory it did not
	// scan. Others are about its config, and refusing on those would refuse
	// every commit.
	notRead = regexp.MustCompile(`^\S+ \S+ (?:skipping|could |error=|issue reading file|failed scan directory|partial scan)`)
	// chosen matches what the gate's own command or rules leave out.
	chosen = regexp.MustCompile(`^\S+ \S+ (?:skipping file: too large|skipping archive: exceeds|skipping unknown archive type|Invalid \.gitleaksignore entry) `)
)

// unread returns the first line of gitleaks' log that says a file was not
// read, or "".
func unread(log []byte) string {
	for line := range bytes.Lines(ansiColor.ReplaceAll(log, nil)) {
		if line = bytes.TrimSpace(line); !readAll(line) && notRead.Match(line) && !chosen.Match(line) {
			return string(line)
		}
	}
	return ""
}

// pathFlags are the gitleaks flags that name a file it reads.
var pathFlags = []string{flagConfig, "-c", "--gitleaks-ignore-path", "-i", "--baseline-path", "-b"}

// toolRun is a gitleaks command that ran in base, made ready to run in a copy
// of it: the files its flags name stay the ones in base.
type toolRun struct {
	base string
	argv []string
	conf string // the config gitleaks reads, or ""
	// own holds the config and the baseline: gitleaks does not scan them.
	own map[string]bool
}

func mirroredRun(argv []string, base string) toolRun {
	abs := func(p string) string {
		if p == "" || filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(base, p)
	}
	t := toolRun{base: base, argv: slices.Clone(argv[:3]), own: map[string]bool{}}
	if strings.ContainsRune(argv[0], filepath.Separator) {
		t.argv[0] = abs(argv[0])
	}
	ignore := ""
	for args := argv[3:]; len(args) > 0; args = args[1:] {
		name, value, inline := splitFlag(args[0])
		if !slices.Contains(pathFlags, name) {
			t.argv = append(t.argv, args[0])
			continue
		}
		if !inline && len(args) > 1 {
			args = args[1:]
			value = args[0]
		}
		value = abs(value)
		t.argv = append(t.argv, name, value)
		switch name {
		case flagConfig, "-c":
			t.conf = value
		case "--gitleaks-ignore-path", "-i":
			ignore = value
		default:
			t.own[value] = true
		}
	}
	if ignore == "" {
		t.argv = append(t.argv, "--gitleaks-ignore-path", base)
	}
	if t.conf == "" {
		t.conf = abs(defaultConfig(base))
	}
	// Without a config the tree has none either: a staged one does not count.
	t.own[cmp.Or(t.conf, abs(gitleaksConfig))] = true
	// A higher level would hide the warning about a skipped file.
	t.argv = append(t.argv, "--log-level", "warn")
	return t
}

// splitFlag splits --name=value, -n=value and -nvalue.
func splitFlag(arg string) (name, value string, inline bool) {
	if len(arg) > 2 && arg[0] == '-' && arg[1] != '-' {
		return arg[:2], strings.TrimPrefix(arg[2:], "="), true
	}
	return strings.Cut(arg, "=")
}

// defaultConfig is the config file gitleaks reads in base when no flag names
// one, or "" when there is none or its text is in the environment.
func defaultConfig(base string) string {
	if p := os.Getenv("GITLEAKS_CONFIG"); p != "" || os.Getenv("GITLEAKS_CONFIG_TOML") != "" {
		return p
	}
	if _, err := os.Stat(filepath.Join(base, gitleaksConfig)); err != nil {
		return ""
	}
	return gitleaksConfig
}

// argv is the command for this mirror. The config may extend another by a
// path relative to base.
func (m *mirror) argv(t toolRun) ([]string, error) {
	conf := t.conf
	if text := os.Getenv("GITLEAKS_CONFIG_TOML"); conf == "" && text != "" {
		conf = filepath.Join(m.dir, "env.toml")
		if err := os.WriteFile(conf, []byte(text), 0o600); err != nil { //nolint:gosec // G703: a file in our own directory
			return nil, fmt.Errorf("mirror: %w", err)
		}
	}
	conf, err := m.absExtend(conf, t.base, 0)
	if err != nil || conf == "" {
		return t.argv, err
	}
	return append(slices.Clone(t.argv), flagConfig, conf), nil // the last one counts
}

// maxExtend is how many configs gitleaks lets one extend, one after another.
const maxExtend = 2

// absExtend returns conf, or the path of a copy in which the configs it
// extends are named by absolute paths. A config it cannot read is left for
// gitleaks to report.
func (m *mirror) absExtend(conf, base string, depth int) (string, error) {
	raw, err := os.ReadFile(conf) //nolint:gosec // G304: the gate's own gitleaks config
	var doc map[string]any
	if err != nil || depth > maxExtend || toml.Unmarshal(raw, &doc) != nil {
		return conf, nil //nolint:nilerr // gitleaks reports a config it cannot read
	}
	extend, _ := doc[foldKey(doc, "extend")].(map[string]any)
	key := foldKey(extend, "path")
	named, _ := extend[key].(string)
	if named == "" {
		return conf, nil
	}
	abs := named
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(base, abs)
	}
	if abs, err = m.absExtend(abs, base, depth+1); err != nil || abs == named {
		return conf, err
	}
	extend[key] = abs
	if raw, err = toml.Marshal(doc); err != nil {
		return "", fmt.Errorf("config %s: %w", conf, err)
	}
	out := filepath.Join(m.dir, "config-"+strconv.Itoa(depth)+".toml")
	if err := os.WriteFile(out, raw, 0o600); err != nil {
		return "", fmt.Errorf("mirror: %w", err)
	}
	return out, nil
}

// foldKey finds a key as gitleaks does, in any case.
func foldKey(m map[string]any, name string) string {
	for k := range m {
		if strings.EqualFold(k, name) {
			return k
		}
	}
	return name
}

// eachBlob calls fn with the content of every file, read from git's object
// database in one process.
func (r *Runner) eachBlob(ctx context.Context, files []stagedFile, fn func(stagedFile, []byte) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var ids strings.Builder
	for _, f := range files {
		ids.WriteString(f.oid + "\n")
	}
	cmd := r.stagedGit(ctx, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(ids.String())
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("git cat-file: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git cat-file: %w", err)
	}
	out := bufio.NewReader(pipe)
	for _, f := range files {
		raw, err := readBlob(out)
		if err == nil {
			err = fn(f, raw)
		}
		if err != nil {
			cancel()
			_ = cmd.Wait()
			return fmt.Errorf("%s: %w", f.rel, err)
		}
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("git cat-file: %w", err)
	}
	return nil
}

// readBlob reads one "<id> blob <size>\n<content>\n" answer.
func readBlob(out *bufio.Reader) ([]byte, error) {
	head, err := out.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("git cat-file: %w", err)
	}
	f := strings.Fields(head)
	if len(f) != 3 || f[1] != "blob" {
		return nil, fmt.Errorf("git cat-file: %s", strings.TrimSpace(head))
	}
	size, err := strconv.ParseInt(f[2], 10, 63)
	if err != nil {
		return nil, fmt.Errorf("git cat-file: %w", err)
	}
	raw := make([]byte, size+1) // and the newline
	if _, err := io.ReadFull(out, raw); err != nil {
		return nil, fmt.Errorf("git cat-file: %w", err)
	}
	return raw[:size], nil
}

// addNew appends the findings of more that fs does not hold: a file that is
// the same in the index and the working tree is reported once.
func addNew(fs, more []finding.Finding) []finding.Finding {
	for _, m := range more {
		if !slices.ContainsFunc(fs, func(f finding.Finding) bool {
			return f.File == m.File && f.Rule == m.Rule && f.Line == m.Line && f.Col == m.Col && f.Message == m.Message
		}) {
			fs = append(fs, m)
		}
	}
	return fs
}
