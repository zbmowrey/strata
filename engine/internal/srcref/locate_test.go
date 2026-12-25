package srcref

import (
	"context"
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
	p = NewProber()
	if c := p.Content(ctx, p.Locate(ctx, Ref{Path: filepath.Join(clone, "app", "new.md")})); c.Hash != HashBytes([]byte("new\n")) {
		t.Errorf("on the default branch only: %+v", c)
	}
	// A tracked file of the main work tree that the worktree's commit dropped is gone.
	gitOn(t, linked, day, "rm", "--quiet", "keep.md")
	gitOn(t, linked, day, "commit", "--quiet", "-m", "drop keep")
	gitOn(t, linked, day, "merge", "--quiet", "-m", "merge", "origin/main")
	gone(linked, "keep.md")
}
