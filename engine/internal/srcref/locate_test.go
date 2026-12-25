package srcref

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestLocate: a file missing from the checkout is looked up in the main work
// tree (untracked files) and on the remote's default branch before it counts as
// gone; one that HEAD deleted stays gone.
func TestLocate(t *testing.T) {
	t.Parallel()
	const day = "2026-10-01"
	base := t.TempDir()
	up, clone, linked := filepath.Join(base, "up"), filepath.Join(base, "clone"), filepath.Join(base, "linked")
	gitOn(t, base, day, "init", "--quiet", "-b", "main", up)
	testutil.WriteFile(t, up, "keep.md", "keep\n")
	testutil.WriteFile(t, up, "old.md", "old\n")
	gitOn(t, up, day, "add", "-A")
	gitOn(t, up, day, "commit", "--quiet", "-m", "v1")
	gitOn(t, base, day, "clone", "--quiet", up, clone)
	gitOn(t, clone, day, "checkout", "--quiet", "-b", "feature")
	gitOn(t, clone, day, "rm", "--quiet", "old.md")
	gitOn(t, clone, day, "commit", "--quiet", "-m", "drop old")
	gitOn(t, clone, day, "worktree", "add", "--quiet", "-b", "garden", linked)
	testutil.WriteFile(t, clone, "state/result.md", "result\n")

	ctx := context.Background()
	gone := func(dir, rel string) {
		t.Helper()
		ref := Ref{Path: filepath.Join(dir, rel)}
		if got := NewProber().Locate(ctx, ref); got != ref {
			t.Errorf("%s: %+v, want it unchanged", rel, got)
		}
	}
	gone(clone, "keep.md") // present: read where it is
	gone(clone, "old.md")  // deleted by HEAD, which holds all of origin/main
	gone(clone, "never/was.md")
	gone(t.TempDir(), "outside.md")

	p := NewProber()
	if c := p.Content(ctx, p.Locate(ctx, Ref{Path: filepath.Join(linked, "state", "result.md")})); c.Hash != HashBytes([]byte("result\n")) {
		t.Errorf("untracked in the main work tree: %+v", c)
	}

	testutil.WriteFile(t, up, "app/new.md", "new\n")
	gitOn(t, up, day, "add", "-A")
	gitOn(t, up, day, "commit", "--quiet", "-m", "v2")
	gitOn(t, clone, day, "fetch", "--quiet")
	gone(clone, "old.md") // still deleted by the branch, which now lacks a commit of origin/main
	if err := os.Remove(filepath.Join(clone, "keep.md")); err != nil {
		t.Fatal(err)
	}
	gone(clone, "keep.md") // removed from the checkout, not committed
	gitOn(t, clone, day, "checkout", "--quiet", "keep.md")
	if err := os.Symlink("old.md", filepath.Join(clone, "link.md")); err != nil {
		t.Fatal(err)
	}
	gone(clone, "link.md") // a dangling link
	p = NewProber()
	if c := p.Content(ctx, p.Locate(ctx, Ref{Path: filepath.Join(clone, "app", "new.md")})); c.Hash != HashBytes([]byte("new\n")) {
		t.Errorf("on the default branch only: %+v", c)
	}
	// A path is taken literally, not as a glob that a tracked file matches.
	testutil.WriteFile(t, clone, "app/i/page.tsx", "i\n")
	gitOn(t, clone, day, "add", "app/i/page.tsx")
	testutil.WriteFile(t, clone, "app/[id]/page.tsx", "id\n")
	if c := p.Content(ctx, p.Locate(ctx, Ref{Path: filepath.Join(linked, "app", "[id]", "page.tsx")})); c.Hash != HashBytes([]byte("id\n")) {
		t.Errorf("path with brackets: %+v", c)
	}
	// A bare repository's folder is not a work tree.
	bare := filepath.Join(base, "bare")
	gitOn(t, base, day, "clone", "--quiet", "--bare", up, filepath.Join(bare, ".git"))
	gitOn(t, filepath.Join(bare, ".git"), day, "worktree", "add", "--quiet", "-b", "wt", filepath.Join(bare, "wt"))
	testutil.WriteFile(t, bare, "stray.md", "stray\n")
	gone(filepath.Join(bare, "wt"), "stray.md")
	// A tracked file of the main work tree that the worktree's commit dropped is gone.
	gitOn(t, linked, day, "rm", "--quiet", "keep.md")
	gitOn(t, linked, day, "commit", "--quiet", "-m", "drop keep")
	gitOn(t, linked, day, "merge", "--quiet", "-m", "merge", "origin/main")
	gone(linked, "keep.md")
}

// TestLocateStaysGone: a ref is left as it is when the checkout itself accounts
// for the file, although another place holds one of the same name.
func TestLocateStaysGone(t *testing.T) {
	t.Parallel()
	const day = "2026-10-01"
	base := t.TempDir()
	up, clone, linked := filepath.Join(base, "up"), filepath.Join(base, "clone"), filepath.Join(base, "linked")
	gitOn(t, base, day, "init", "--quiet", "-b", "main", up)
	testutil.WriteFile(t, up, "keep.md", "keep\n")
	gitOn(t, up, day, "add", "-A")
	gitOn(t, up, day, "commit", "--quiet", "-m", "v1")
	gitOn(t, base, day, "clone", "--quiet", up, clone)
	gitOn(t, clone, day, "worktree", "add", "--quiet", "-b", "garden", linked)

	// A dangling link of the worktree, where the main work tree has an untracked file.
	testutil.WriteFile(t, clone, "link.md", "untracked\n")
	if err := os.Symlink("nowhere.md", filepath.Join(linked, "link.md")); err != nil {
		t.Fatal(err)
	}
	// A file that the branch and the default branch each added, removed from the checkout.
	testutil.WriteFile(t, up, "both.md", "theirs\n")
	gitOn(t, up, day, "add", "-A")
	gitOn(t, up, day, "commit", "--quiet", "-m", "v2")
	gitOn(t, clone, day, "fetch", "--quiet")
	testutil.WriteFile(t, linked, "both.md", "ours\n")
	gitOn(t, linked, day, "add", "both.md")
	gitOn(t, linked, day, "commit", "--quiet", "-m", "ours")
	if err := os.Remove(filepath.Join(linked, "both.md")); err != nil {
		t.Fatal(err)
	}

	for _, rel := range []string{"link.md", "both.md"} {
		ref := Ref{Path: filepath.Join(linked, rel)}
		if got := NewProber().Locate(context.Background(), ref); got != ref {
			t.Errorf("%s: %+v, want it unchanged", rel, got)
		}
	}
}
