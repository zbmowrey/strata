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
// other ref is returned as it is, and so is a file that HEAD deleted.
func (p *Prober) Locate(ctx context.Context, ref Ref) Ref {
	if ref.Rev != "" || ref.Versioned() {
		return ref
	}
	if _, err := os.Stat(ref.Path); !errors.Is(err, fs.ErrNotExist) {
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
	if !p.revOK(ctx, top, defaultRev) {
		return ref
	}
	if _, err := p.git(ctx, top, "merge-base", "--is-ancestor", defaultRev, "HEAD"); err == nil {
		return ref // HEAD holds all of the default branch, so it deleted the file
	}
	if _, err := p.git(ctx, top, "cat-file", "-e", defaultRev+":"+rel); err != nil {
		return ref
	}
	return Ref{Repo: top, Rev: defaultRev, Path: rel}
}

// untrackedInMain finds rel in the main work tree of the linked worktree top,
// when git does not track it there. A tracked file is not taken: the worktree's
// commit does without it.
func (p *Prober) untrackedInMain(ctx context.Context, top, rel string) (string, bool) {
	common, err := p.git(ctx, top, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || filepath.Base(common) != ".git" {
		return "", false
	}
	root := filepath.Dir(common)
	file := filepath.Join(root, filepath.FromSlash(rel))
	if root == top {
		return "", false
	}
	if _, err := os.Stat(file); err != nil {
		return "", false
	}
	tracked, err := p.git(ctx, root, "ls-files", "--", rel)
	return file, err == nil && strings.TrimSpace(tracked) == ""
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
