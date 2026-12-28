package gates

import (
	"bufio"
	"bytes"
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
	stagedPrefix = "gitleaks-staged-"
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

// scansStaged reports whether g gets the staged content besides the tree.
func (g *Gate) scansStaged(req Request) bool {
	return req.Stage == StageCommit && g.Scope == ScopeRepo && isTreeScan(g, g.stagedArgv(req))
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
	s := &stagedScan{r: r, g: g, argv: g.stagedArgv(req), known: map[digest]bool{}}
	if scan, ok := r.newSecretScan(g, s.argv); ok && !r.NoCache {
		if clean := readCleanFiles(scan.cachePath(scan.store)); !clean.due(scan.start) {
			s.known = clean.contents
		}
	}
	files = slices.DeleteFunc(slices.Clone(files), func(f stagedFile) bool {
		return g.Workdir != "" && !strings.HasPrefix(f.rel, g.Workdir+"/")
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
	held, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	return held, func() {
		interrupted := held.Err() != nil && ctx.Err() == nil
		stop()
		if p, err := os.FindProcess(os.Getpid()); err == nil && interrupted {
			_ = p.Signal(os.Interrupt)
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
	r     *Runner
	g     *Gate
	argv  []string
	known map[digest]bool // content the tree scan found clean, by path
}

// round copies files into a private directory and scans it. It returns the
// files whose copy would replace another one (names that differ only in case,
// on a file system that ignores it); they need a round of their own.
func (s *stagedScan) round(ctx context.Context, files []stagedFile) (status string, fs []finding.Finding, rest []stagedFile, err error) {
	mirror, err := s.newMirror()
	if err != nil {
		return "", nil, nil, err
	}
	defer func() { _ = os.RemoveAll(mirror) }()
	var given []scanned
	err = s.r.eachBlob(ctx, files, func(f stagedFile, raw []byte) error {
		sum := sha256.Sum256(raw)
		if s.known[newDigest("content", f.rel, hex.EncodeToString(sum[:]))] {
			return nil
		}
		copied, err := writeNew(mirror, f.rel, raw)
		switch {
		case err != nil:
			return err
		case copied:
			given = append(given, scanned{rel: f.rel, size: int64(len(raw))})
		default:
			rest = append(rest, f)
		}
		return nil
	})
	if err != nil || len(given) == 0 {
		return StatusCached, nil, nil, err
	}
	status, fs, err = s.scan(ctx, mirror, given)
	return status, fs, rest, err
}

func (s *stagedScan) newMirror() (string, error) {
	dir := s.r.Inst.Path(filepath.FromSlash(CacheDir))
	old, _ := filepath.Glob(filepath.Join(dir, stagedPrefix+"*"))
	for _, d := range old {
		if fi, err := os.Lstat(d); err == nil && time.Since(fi.ModTime()) > staleMirror {
			_ = os.RemoveAll(d)
		}
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("mirror: %w", err)
	}
	mirror, err := os.MkdirTemp(dir, stagedPrefix)
	if err != nil {
		return "", fmt.Errorf("mirror: %w", err)
	}
	return mirror, nil
}

// writeNew writes raw at rel below mirror; copied is false when something
// that is not this file already has the name.
func writeNew(mirror, rel string, raw []byte) (copied bool, err error) {
	p := filepath.Join(mirror, filepath.FromSlash(rel))
	err = os.MkdirAll(filepath.Dir(p), 0o700)
	if err == nil {
		if _, serr := os.Lstat(p); serr == nil {
			return false, nil
		}
		err = os.WriteFile(p, raw, 0o600)
	}
	if errors.Is(err, syscall.ENOTDIR) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("mirror: %w", err)
	}
	return true, nil
}

// scan runs the gate's command in mirror. Fingerprints for the baseline come
// from the staged text, which the working tree may no longer hold.
func (s *stagedScan) scan(ctx context.Context, mirror string, given []scanned) (string, []finding.Finding, error) {
	base := s.r.Inst.Path(filepath.FromSlash(s.g.Workdir))
	dir := filepath.Join(mirror, filepath.FromSlash(s.g.Workdir))
	argv, conf := mirroredArgv(s.argv, base)
	linkExtended(conf, base, dir)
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
	if !intact(mirror, given) {
		return "", nil, errors.New("a copy vanished during the scan")
	}
	if s.g.Baseline != "" {
		if b, err := LoadBaseline(s.r.Inst.Path(filepath.FromSlash(s.g.Baseline)), s.g.ID); err == nil {
			fs, _, _ = b.apply(fs, NewFingerprinter(mirror), func(string) bool { return false })
		}
	}
	return status, fs, nil
}

// chosen matches warnings about the user's own settings, not about a file
// that gitleaks failed to read.
var chosen = regexp.MustCompile(`^\S+ WRN (?:Invalid \.gitleaksignore entry|skipping file: too large) `)

// unread returns the first line of gitleaks' log that may mean a file was
// not read, or "".
func unread(log []byte) string {
	for line := range bytes.Lines(ansiColor.ReplaceAll(log, nil)) {
		if line = bytes.TrimSpace(line); !chosen.Match(line) && !readAll(line) {
			return string(line)
		}
	}
	return ""
}

// pathFlags are the gitleaks flags that name a file it reads.
var pathFlags = []string{flagConfig, "-c", "--gitleaks-ignore-path", "-i", "--baseline-path", "-b"}

// mirroredArgv makes a command that ran in base run in a copy of it: the
// files its flags name, and those gitleaks looks for by itself, stay the ones
// in base. conf is the config gitleaks will read, or "".
func mirroredArgv(argv []string, base string) (out []string, conf string) {
	abs := func(p string) string {
		if p == "" || filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(base, p)
	}
	out = append(out, argv[:3]...)
	if strings.ContainsRune(out[0], filepath.Separator) {
		out[0] = abs(out[0])
	}
	ignore := ""
	for args := argv[3:]; len(args) > 0; args = args[1:] {
		name, value, inline := strings.Cut(args[0], "=")
		if !slices.Contains(pathFlags, name) {
			out = append(out, args[0])
			continue
		}
		if !inline && len(args) > 1 {
			args = args[1:]
			value = args[0]
		}
		value = abs(value)
		out = append(out, name, value)
		switch name {
		case flagConfig, "-c":
			conf = value
		case "--gitleaks-ignore-path", "-i":
			ignore = value
		}
	}
	if ignore == "" {
		out = append(out, "--gitleaks-ignore-path", base)
	}
	if conf == "" {
		if conf = abs(defaultConfig(base)); conf != "" {
			out = append(out, flagConfig, conf)
		}
	}
	// A higher level would hide the warning about a skipped file.
	return append(out, "--log-level", "warn"), conf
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

// linkExtended links the configs that conf extends by a relative path into
// dir, where gitleaks looks for them; it does not scan links. gitleaks itself
// stops at a depth of two.
func linkExtended(conf, base, dir string) {
	for range 2 {
		raw, err := os.ReadFile(conf) //nolint:gosec // G304: the gate's own gitleaks config
		var c struct {
			Extend struct {
				Path string `toml:"path"`
			} `toml:"extend"`
		}
		if err != nil || toml.Unmarshal(raw, &c) != nil || !filepath.IsLocal(c.Extend.Path) {
			return
		}
		conf = filepath.Join(base, c.Extend.Path)
		link := filepath.Join(dir, c.Extend.Path)
		_ = os.MkdirAll(filepath.Dir(link), 0o700)
		_ = os.Symlink(conf, link)
	}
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
