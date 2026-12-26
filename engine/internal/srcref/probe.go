package srcref

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/gitenv"
)

// How a change was established.
const (
	ViaGit     = "git"
	ViaMtime   = "mtime"
	ViaMissing = "missing"
	ViaHash    = "hash"
	// ViaDirectory: a directory now has the name of a file that was hashed.
	ViaDirectory = "directory"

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
// be read) is set; otherwise Hash (the source hash: HashContent) and Full
// (the hash of the raw bytes, which hashes recorded before v0.1.42 cover)
// are.
type Content struct {
	Hash, Full               string
	Missing, Dir, Unresolved bool
}

// Matches reports whether a recorded source hash still holds for c: it
// equals the source hash, or the raw-bytes hash an older stamp recorded.
func (c Content) Matches(recorded string) bool {
	return recorded != "" && c.Hash != "" && (recorded == c.Hash || recorded == c.Full)
}

// Prober reads cited files, caching git lookups per directory, repository and
// rev: it sees a repository as it was when first asked. Safe for concurrent use.
type Prober struct {
	places   memo[place]
	revs     memo[bool]    // repo+"\x00"+rev → resolves to a commit
	mains    memo[string]  // top → main work tree ("" = top is not a linked one)
	indexes  memo[pathSet] // top → what its index holds (nil = unreadable)
	defaults memo[*ahead]  // top → its default branch against HEAD (nil = unreadable)
	dropped  memo[pathSet] // top → what the default branch deleted since HEAD left it
}

// place is where a directory lies in its git work tree.
type place struct {
	top    string // "" = not in a work tree
	prefix string // the directory below top, "" or ending in "/"
}

// NewProber returns an empty Prober.
func NewProber() *Prober { return &Prober{} }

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

// place asks git where dir lies.
func (p *Prober) place(ctx context.Context, dir string) place {
	return p.places.get(dir, func() place {
		out, err := p.git(ctx, dir, "rev-parse", "--show-toplevel", "--show-prefix")
		if err != nil {
			return place{}
		}
		top, prefix, _ := strings.Cut(out, "\n")
		return place{top: top, prefix: prefix}
	})
}

// top returns dir's git top level, or "" when dir is not in a work tree.
func (p *Prober) top(ctx context.Context, dir string) string { return p.place(ctx, dir).top }

func (p *Prober) revOK(ctx context.Context, repo, rev string) bool {
	return p.revs.get(repo+"\x00"+rev, func() bool {
		_, err := p.git(ctx, repo, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
		return err == nil
	})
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
	h, full, err := HashFileBoth(ref.Path)
	if err != nil {
		return Content{Unresolved: true}
	}
	return Content{Hash: h, Full: full}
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
	return Content{Hash: HashContent(ref.Path, raw), Full: HashBytes(raw)}
}

// historyLimit bounds how many past versions of one file BodyUnchanged reads.
const historyLimit = 50

// BodyUnchanged reports whether a markdown file's claim content (Body) is
// the same now as in the version a source was recorded against, so a change
// that touched only its frontmatter is not drift. The recorded version is,
// with a hash, the newest one in the file's git history whose raw bytes or
// Body hash to it (a hash recorded before v0.1.42 covers the raw bytes);
// without one, the last version committed on or before the at day. It is
// false when that version cannot be found (not markdown with frontmatter,
// not in git, too far back) or its body differs: the caller keeps the drift.
func (p *Prober) BodyUnchanged(ctx context.Context, ref Ref, hash, at string) bool {
	if !bodyExts[strings.ToLower(filepath.Ext(ref.Path))] || ref.Versioned() {
		return false
	}
	cur := p.Content(ctx, ref)
	if cur.Hash == "" || cur.Hash == cur.Full {
		return false // unreadable, or no frontmatter now: nothing to discount
	}
	dir, rev, spec, ok := p.historySpec(ctx, ref)
	if !ok {
		return false
	}
	args := []string{"log", "--format=%H", "-n", strconv.Itoa(historyLimit)}
	if hash == "" {
		args = []string{"log", "--format=%H", "-1", "--before=" + at + "T23:59:59"}
	}
	out, err := p.git(ctx, dir, append(args, rev, "--", spec)...)
	if err != nil || out == "" {
		return false
	}
	for _, sha := range strings.Fields(out) {
		raw, err := p.gitRaw(ctx, dir, "cat-file", "blob", sha+":"+spec)
		if err != nil {
			continue
		}
		body := HashContent(ref.Path, raw)
		if hash == "" || hash == body || hash == HashBytes(raw) {
			return body == cur.Hash
		}
	}
	return false
}

// historySpec names where to read a ref's history: the directory to run git
// in, the rev, and the path as git takes it there.
func (p *Prober) historySpec(ctx context.Context, ref Ref) (dir, rev, spec string, ok bool) {
	if ref.Rev != "" {
		top, ok := p.revTop(ctx, ref)
		return top, ref.Rev, ref.Path, ok
	}
	dir = filepath.Dir(ref.Path)
	if p.top(ctx, dir) == "" {
		return "", "", "", false
	}
	return dir, "HEAD", "./" + filepath.Base(ref.Path), true
}
