package srcref

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// defaultRev is the remote's default branch as last fetched.
const defaultRev = "origin/HEAD"

// Locate returns where to read a working-tree ref whose file is not in the
// checkout but is not gone either: a file the main work tree holds untracked
// (a linked worktree, such as the garden's, never has those), or one on the
// remote's default branch that the checked-out branch does not have yet. Any
// other ref is returned as it is, and so is a file that the branch or the
// checkout deleted.
func (p *Prober) Locate(ctx context.Context, ref Ref) Ref {
	if ref.Rev != "" || ref.Versioned() {
		return ref
	}
	// Lstat: a dangling link is in the checkout, and its target is what is gone.
	if _, err := os.Lstat(ref.Path); !errors.Is(err, fs.ErrNotExist) {
		return ref
	}
	dir := existingDir(ref.Path)
	top := p.top(ctx, dir)
	if top == "" {
		return ref
	}
	prefix, err := p.git(ctx, dir, "rev-parse", "--show-prefix")
	if err != nil {
		return ref
	}
	below, err := filepath.Rel(dir, ref.Path)
	if err != nil {
		return ref
	}
	rel := path.Join(prefix, filepath.ToSlash(below))
	if file, ok := p.untrackedInMain(ctx, top, rel); ok {
		return Ref{Path: file}
	}
	if !p.revOK(ctx, top, defaultRev) || !p.newOnDefault(ctx, top, rel) {
		return ref
	}
	return Ref{Repo: top, Rev: defaultRev, Path: rel}
}

// newOnDefault reports whether rel came to the default branch after HEAD left
// it. When HEAD or the merge base has the file, the checkout or its branch
// deleted it.
func (p *Prober) newOnDefault(ctx context.Context, top, rel string) bool {
	base, err := p.git(ctx, top, "merge-base", defaultRev, "HEAD")
	if err != nil {
		return false
	}
	has := func(rev string) bool {
		_, err := p.git(ctx, top, "cat-file", "-e", rev+":"+rel)
		return err == nil
	}
	return has(defaultRev) && !has(base) && !has("HEAD")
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
	tracked, err := p.git(ctx, root, "--literal-pathspecs", "ls-files", "--", rel)
	return file, err == nil && strings.TrimSpace(tracked) == ""
}

// mainWorkTree returns the main work tree of the linked worktree top. ok is
// false when top is not a linked worktree, or belongs to a bare repository.
func (p *Prober) mainWorkTree(ctx context.Context, top string) (root string, ok bool) {
	common, err := p.git(ctx, top, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || filepath.Base(common) != ".git" {
		return "", false
	}
	root = filepath.Dir(common)
	return root, root != top && p.top(ctx, root) == root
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
