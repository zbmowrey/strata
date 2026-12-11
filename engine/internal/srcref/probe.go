package srcref

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zbmowrey/strata/engine/internal/gitenv"
)

// How a change was established.
const (
	ViaGit     = "git"
	ViaMtime   = "mtime"
	ViaMissing = "missing"
	ViaHash    = "hash"

	gitTimeout = 10 * time.Second
)

// Change is when a cited file last changed. Via is git, mtime or missing;
// Date is empty when missing. Unresolved means it could not be determined
// (not a git repo for a rev ref, an unknown rev, a git failure).
type Change struct {
	Date, Via  string
	Unresolved bool
}

// Content is a cited file's current content hash. At most one of Missing
// (no such file), Dir (a directory: not hashed) and Unresolved (could not
// be read) is set; otherwise Hash is.
type Content struct {
	Hash                     string
	Missing, Dir, Unresolved bool
}

// Prober reads cited files, caching git lookups per directory and rev.
// Safe for concurrent use.
type Prober struct {
	tops map[string]string // dir → top level ("" = not in a git work tree)
	revs map[string]bool   // repo+"\x00"+rev → resolves to a commit
	mu   sync.Mutex
}

// NewProber returns an empty Prober.
func NewProber() *Prober {
	return &Prober{tops: map[string]string{}, revs: map[string]bool{}}
}

func (p *Prober) gitRaw(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // G204: fixed program, engine-built arguments
	cmd.Dir = dir
	cmd.Env = gitenv.Clean(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func (p *Prober) git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := p.gitRaw(ctx, dir, args...)
	return strings.TrimSpace(string(out)), err
}

// top returns dir's git top level, or "" when dir is not in a work tree.
func (p *Prober) top(ctx context.Context, dir string) string {
	p.mu.Lock()
	t, ok := p.tops[dir]
	p.mu.Unlock()
	if ok {
		return t
	}
	t, err := p.git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		t = ""
	}
	p.mu.Lock()
	p.tops[dir] = t
	p.mu.Unlock()
	return t
}

func (p *Prober) revOK(ctx context.Context, repo, rev string) bool {
	k := repo + "\x00" + rev
	p.mu.Lock()
	ok, seen := p.revs[k]
	p.mu.Unlock()
	if seen {
		return ok
	}
	_, err := p.git(ctx, repo, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	ok = err == nil
	p.mu.Lock()
	p.revs[k] = ok
	p.mu.Unlock()
	return ok
}

// revTop returns the top level of ref.Repo when ref.Rev resolves there.
func (p *Prober) revTop(ctx context.Context, ref Ref) (string, bool) {
	if fi, err := os.Stat(ref.Repo); err != nil || !fi.IsDir() {
		return "", false
	}
	top := p.top(ctx, ref.Repo)
	return top, top != "" && p.revOK(ctx, top, ref.Rev)
}

// LastChange reports when ref's file last changed.
func (p *Prober) LastChange(ctx context.Context, ref Ref) Change {
	if ref.Versioned() {
		return Change{Unresolved: true} // nothing to read: callers skip these
	}
	if ref.Rev != "" {
		return p.changeAtRev(ctx, ref)
	}
	fi, err := os.Stat(ref.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return Change{Via: ViaMissing}
		}
		return Change{Unresolved: true}
	}
	dir, name := filepath.Dir(ref.Path), filepath.Base(ref.Path)
	if fi.IsDir() {
		dir, name = ref.Path, "."
	}
	if p.top(ctx, dir) != "" {
		// Untracked or ignored files have no history: fall back to mtime.
		if out, err := p.git(ctx, dir, "log", "-1", "--format=%cs", "--", name); err == nil && out != "" {
			return Change{Date: out, Via: ViaGit}
		}
	}
	return Change{Date: fi.ModTime().Local().Format(time.DateOnly), Via: ViaMtime}
}

// changeAtRev reports when ref.Path last changed as of ref.Rev in ref.Repo.
func (p *Prober) changeAtRev(ctx context.Context, ref Ref) Change {
	top, ok := p.revTop(ctx, ref)
	if !ok {
		return Change{Unresolved: true}
	}
	if _, err := p.git(ctx, top, "cat-file", "-e", ref.Rev+":"+ref.Path); err != nil {
		return Change{Via: ViaMissing}
	}
	out, err := p.git(ctx, top, "log", "-1", "--format=%cs", ref.Rev, "--", ref.Path)
	if err != nil || out == "" {
		return Change{Unresolved: true}
	}
	return Change{Date: out, Via: ViaGit}
}

// Content hashes ref's file as it is now: the working-tree file, or for a
// "<dir> <rev>:<path>" ref the blob at that rev.
func (p *Prober) Content(ctx context.Context, ref Ref) Content {
	if ref.Versioned() {
		return Content{Unresolved: true} // nothing to read: callers skip these
	}
	if ref.Rev != "" {
		return p.contentAtRev(ctx, ref)
	}
	fi, err := os.Stat(ref.Path)
	switch {
	case os.IsNotExist(err):
		return Content{Missing: true}
	case err != nil:
		return Content{Unresolved: true}
	case fi.IsDir():
		return Content{Dir: true}
	}
	h, err := HashFile(ref.Path)
	if err != nil {
		return Content{Unresolved: true}
	}
	return Content{Hash: h}
}

func (p *Prober) contentAtRev(ctx context.Context, ref Ref) Content {
	top, ok := p.revTop(ctx, ref)
	if !ok {
		return Content{Unresolved: true}
	}
	obj := ref.Rev + ":" + ref.Path
	switch typ, err := p.git(ctx, top, "cat-file", "-t", obj); {
	case err != nil:
		return Content{Missing: true}
	case typ == "tree":
		return Content{Dir: true}
	case typ != "blob":
		return Content{Unresolved: true}
	}
	raw, err := p.gitRaw(ctx, top, "cat-file", "blob", obj)
	if err != nil {
		return Content{Unresolved: true}
	}
	return Content{Hash: HashBytes(raw)}
}
