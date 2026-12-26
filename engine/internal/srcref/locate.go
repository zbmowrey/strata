package srcref

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// defaultRev is the remote's default branch as last fetched.
const defaultRev = "origin/HEAD"

// Locate returns where to read a working-tree ref whose file is not in the
// checkout but is not gone either: a file the main work tree holds untracked
// (a linked worktree, such as the garden's, never has those), or one on the
// remote's default branch that the checked-out branch does not have yet. Any
// other ref is returned as it is, and so is a file that the branch or the
// checkout deleted, unless the default branch deleted it too and added it again.
func (p *Prober) Locate(ctx context.Context, ref Ref) Ref {
	if ref.Rev != "" || ref.Versioned() {
		return ref
	}
	// Lstat: a dangling link is in the checkout, and its target is what is gone.
	if _, err := os.Lstat(ref.Path); !errors.Is(err, fs.ErrNotExist) {
		return ref
	}
	dir := existingDir(ref.Path)
	at := p.place(ctx, dir)
	if at.top == "" {
		return ref
	}
	below, err := filepath.Rel(dir, ref.Path)
	if err != nil {
		return ref
	}
	rel := gitName(path.Join(at.prefix, filepath.ToSlash(below)))
	if file, ok := p.untrackedInMain(ctx, at.top, rel); ok {
		return Ref{Path: file}
	}
	if !p.onDefault(ctx, at.top, rel) {
		return ref
	}
	return Ref{Repo: at.top, Rev: defaultRev, Path: rel}
}

// gitName spells a path as git lists it: on macOS git composes accented letters
// (core.precomposeunicode), which a name read from disk may hold decomposed.
func gitName(rel string) string {
	if runtime.GOOS == "darwin" {
		return norm.NFC.String(rel)
	}
	return rel
}

// ahead is a repository's default branch next to its HEAD.
type ahead struct {
	base                string // their merge base
	atHead, atBase, now pathSet
}

// onDefault reports whether the default branch has rel for the checkout to
// catch up with: it came there after HEAD left the branch. When HEAD or the
// merge base has the file, the checkout or its branch deleted it, and the
// default branch counts only if it did so too and then added the file again.
func (p *Prober) onDefault(ctx context.Context, top, rel string) bool {
	a := p.defaults.get(top, func() *ahead { return p.readAhead(ctx, top) })
	if a == nil || !a.now[rel] || a.atHead[rel] {
		return false
	}
	return !a.atBase[rel] || p.dropped.get(top, func() pathSet { return p.deletedSince(ctx, top, a.base) })[rel]
}

func (p *Prober) readAhead(ctx context.Context, top string) *ahead {
	if !p.revOK(ctx, top, defaultRev) {
		return nil
	}
	base, err := p.git(ctx, top, "merge-base", defaultRev, "HEAD")
	if err != nil {
		return nil
	}
	a := &ahead{base: base}
	for rev, set := range map[string]*pathSet{"HEAD": &a.atHead, base: &a.atBase, defaultRev: &a.now} {
		if *set, err = p.tree(ctx, top, rev); err != nil {
			return nil
		}
	}
	return a
}

// deletedSince lists what commits on the default branch deleted after base.
// Only the branch's own line counts: a merged side branch may lack a file that
// the default branch had all along.
func (p *Prober) deletedSince(ctx context.Context, top, base string) pathSet {
	out, err := p.gitRaw(ctx, top, "log", "-m", "--first-parent", "--diff-filter=D", "--no-renames", "--name-only", "-z", "--format=",
		base+".."+defaultRev, "--")
	if err != nil {
		return nil
	}
	set := pathSet{}
	for f := range strings.FieldsFuncSeq(string(out), func(r rune) bool { return r == 0 || r == '\n' }) {
		set[f] = true
	}
	return set
}

// pathSet holds the files of a tree or an index and the directories above them.
type pathSet map[string]bool

func (s pathSet) add(name string) {
	for ; name != "." && !s[name]; name = path.Dir(name) {
		s[name] = true
	}
}

// tree lists what rev holds. A submodule is not in it: its files are not here.
func (p *Prober) tree(ctx context.Context, top, rev string) (pathSet, error) {
	out, err := p.gitRaw(ctx, top, "ls-tree", "-r", "-z", "--full-tree", rev)
	if err != nil {
		return nil, err
	}
	set := pathSet{}
	for entry := range strings.SplitSeq(string(out), "\x00") {
		if meta, name, ok := strings.Cut(entry, "\t"); ok && !strings.Contains(meta, " commit ") {
			set.add(name)
		}
	}
	return set, nil
}

// index lists what git tracks in the work tree root, or nil when it cannot.
func (p *Prober) index(ctx context.Context, root string) pathSet {
	return p.indexes.get(root, func() pathSet {
		out, err := p.gitRaw(ctx, root, "ls-files", "-z")
		if err != nil {
			return nil
		}
		set := pathSet{}
		for name := range strings.SplitSeq(string(out), "\x00") {
			if name != "" {
				set.add(name)
			}
		}
		return set
	})
}

// untrackedInMain finds rel in the main work tree of the linked worktree top,
// when git does not track it there. A tracked file is not taken: the worktree's
// commit does without it.
func (p *Prober) untrackedInMain(ctx context.Context, top, rel string) (string, bool) {
	root, ok := p.mainWorkTree(ctx, top)
	if !ok {
		return "", false
	}
	file := filepath.Join(root, filepath.FromSlash(rel))
	if _, err := os.Stat(file); err != nil {
		return "", false
	}
	tracked := p.index(ctx, root)
	return file, tracked != nil && !tracked[rel]
}

// mainWorkTree returns the main work tree of the linked worktree top. ok is
// false when top is not a linked worktree, or belongs to a bare repository.
func (p *Prober) mainWorkTree(ctx context.Context, top string) (root string, ok bool) {
	root = p.mains.get(top, func() string {
		common, err := p.git(ctx, top, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil || filepath.Base(common) != ".git" {
			return ""
		}
		root := filepath.Dir(common)
		if root == top || p.top(ctx, root) != root {
			return ""
		}
		return root
	})
	return root, root != ""
}

// existingDir returns the closest directory above file that exists.
func existingDir(file string) string {
	dir := filepath.Dir(file)
	for {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() || dir == filepath.Dir(dir) {
			return dir
		}
		dir = filepath.Dir(dir)
	}
}
