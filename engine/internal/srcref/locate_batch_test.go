package srcref

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// countGit puts a git on PATH that logs each call, and returns the count so far.
func countGit(t *testing.T) func() int {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	shim := testutil.WriteFile(t, dir, "bin/git", fmt.Sprintf("#!/bin/sh\necho x >> '%s'\nexec '%s' \"$@\"\n", calls, git))
	if err := os.Chmod(shim, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(shim)+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() int {
		raw, err := os.ReadFile(calls)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return strings.Count(string(raw), "x")
	}
}

// TestLocateManyDeletions: git is asked once per repository, not once per file,
// about files that a commit deleted while the main work tree still has them.
func TestLocateManyDeletions(t *testing.T) { //nolint:paralleltest // t.Setenv puts a counting git on PATH
	const (
		day   = "2026-10-01"
		files = 40
	)
	base := t.TempDir()
	up, clone, linked := filepath.Join(base, "up"), filepath.Join(base, "clone"), filepath.Join(base, "linked")
	gitOn(t, base, day, "init", "--quiet", "-b", "main", up)
	testutil.WriteFile(t, up, "keep.md", "keep\n")
	refs := make([]Ref, files)
	for i := range refs {
		rel := fmt.Sprintf("docs/%d.md", i)
		testutil.WriteFile(t, up, rel, "x\n")
		refs[i] = Ref{Path: filepath.Join(linked, filepath.FromSlash(rel))}
	}
	gitOn(t, up, day, "add", "-A")
	gitOn(t, up, day, "commit", "--quiet", "-m", "v1")
	gitOn(t, base, day, "clone", "--quiet", up, clone)
	gitOn(t, up, day, "rm", "--quiet", "-r", "docs")
	gitOn(t, up, day, "commit", "--quiet", "-m", "drop docs")
	gitOn(t, clone, day, "fetch", "--quiet")
	gitOn(t, clone, day, "worktree", "add", "--quiet", "-b", "garden", linked, "origin/main")

	calls := countGit(t)
	p := NewProber()
	for _, ref := range refs {
		if got := p.Locate(context.Background(), ref); got != ref {
			t.Fatalf("%+v, want %+v unchanged", got, ref)
		}
	}
	if n := calls(); n == 0 || n > 15 {
		t.Errorf("%d git calls for %d files, want 1 to 15", n, files)
	}
}

// TestLocateReadded: a file that the branch deleted, and that the default branch
// deleted and added again, is there; one that the default branch only kept or
// changed is what the branch deleted.
func TestLocateReadded(t *testing.T) {
	t.Parallel()
	const day = "2026-10-01"
	base := t.TempDir()
	up, clone := filepath.Join(base, "up"), filepath.Join(base, "clone")
	gitOn(t, base, day, "init", "--quiet", "-b", "main", up)
	for _, f := range []string{"back.md", "kept.md", "changed.md", "g/back.md"} {
		testutil.WriteFile(t, up, f, "v1\n")
	}
	gitOn(t, up, day, "add", "-A")
	gitOn(t, up, day, "commit", "--quiet", "-m", "v1")
	gitOn(t, base, day, "clone", "--quiet", up, clone)
	gitOn(t, clone, day, "checkout", "--quiet", "-b", "feature")
	gitOn(t, clone, day, "rm", "--quiet", "-r", ".")
	testutil.WriteFile(t, clone, "keep.md", "keep\n")
	gitOn(t, clone, day, "add", "-A")
	gitOn(t, clone, day, "commit", "--quiet", "-m", "drop all")
	gitOn(t, up, day, "rm", "--quiet", "back.md", "g/back.md")
	testutil.WriteFile(t, up, "changed.md", "v2\n")
	gitOn(t, up, day, "commit", "--quiet", "-am", "drop back")
	testutil.WriteFile(t, up, "back.md", "again\n")
	testutil.WriteFile(t, up, "g/back.md", "again\n")
	gitOn(t, up, day, "add", "-A")
	gitOn(t, up, day, "commit", "--quiet", "-m", "back again")
	gitOn(t, clone, day, "fetch", "--quiet")

	ctx := context.Background()
	p := NewProber()
	if c := p.Content(ctx, p.Locate(ctx, Ref{Path: filepath.Join(clone, "back.md")})); c.Hash != HashBytes([]byte("again\n")) {
		t.Errorf("added again on the default branch: %+v", c)
	}
	for _, f := range []string{"kept.md", "changed.md"} {
		ref := Ref{Path: filepath.Join(clone, f)}
		if got := p.Locate(ctx, ref); got != ref {
			t.Errorf("%s: %+v, want it unchanged", f, got)
		}
	}

	// The same for a glob whose only match came back.
	set, err := p.Expand(ctx, "g/*.md", clone, "")
	if err != nil || len(set.Gone) > 0 || len(set.Members) != 1 {
		t.Fatalf("glob: %+v, %v; want one member", set, err)
	}
	if c := p.SetContent(ctx, set); c.Missing || c.Hash != HashBytes([]byte(HashBytes([]byte("again\n"))+"  g/back.md\n")) {
		t.Errorf("glob content: %+v", c)
	}
	if set, err = p.Expand(ctx, "k*t.md", clone, ""); err != nil || len(set.Gone) != 1 {
		t.Errorf("glob of a file the branch deleted: %+v, %v; want it gone", set, err)
	}
}

// TestLocateReaddedByMerge: the default branch's own line decides. A file that
// two merged pull requests dropped and brought back is there; one that a merged
// branch dropped and restored within itself was on the default branch all along.
func TestLocateReaddedByMerge(t *testing.T) {
	t.Parallel()
	const day = "2026-10-01"
	base := t.TempDir()
	up, clone := filepath.Join(base, "up"), filepath.Join(base, "clone")
	gitOn(t, base, day, "init", "--quiet", "-b", "main", up)
	testutil.WriteFile(t, up, "keep.md", "keep\n")
	testutil.WriteFile(t, up, "back.md", "v1\n")
	testutil.WriteFile(t, up, "within.md", "v1\n")
	gitOn(t, up, day, "add", "-A")
	gitOn(t, up, day, "commit", "--quiet", "-m", "v1")
	gitOn(t, base, day, "clone", "--quiet", up, clone)
	gitOn(t, clone, day, "rm", "--quiet", "back.md", "within.md")
	gitOn(t, clone, day, "commit", "--quiet", "-m", "drop both")

	drop := func(f string) {
		gitOn(t, up, day, "rm", "--quiet", f)
		gitOn(t, up, day, "commit", "--quiet", "-m", "drop "+f)
	}
	restore := func(f string) {
		testutil.WriteFile(t, up, f, "again\n")
		gitOn(t, up, day, "add", f)
		gitOn(t, up, day, "commit", "--quiet", "-m", "restore "+f)
	}
	for i, change := range []func(){
		func() { drop("back.md") },
		func() { restore("back.md") },
		func() { drop("within.md"); restore("within.md") },
	} {
		branch := fmt.Sprintf("pr-%d", i)
		gitOn(t, up, day, "checkout", "--quiet", "-b", branch)
		change()
		gitOn(t, up, day, "checkout", "--quiet", "main")
		gitOn(t, up, day, "merge", "--quiet", "--no-ff", "-m", "merge "+branch, branch)
	}
	gitOn(t, clone, day, "fetch", "--quiet")

	p := NewProber()
	if got := p.Locate(context.Background(), Ref{Path: filepath.Join(clone, "back.md")}); got.Rev != defaultRev {
		t.Errorf("dropped and restored by two merges: %+v, want it at %s", got, defaultRev)
	}
	ref := Ref{Path: filepath.Join(clone, "within.md")}
	if got := p.Locate(context.Background(), ref); got != ref {
		t.Errorf("dropped and restored within one merge: %+v, want it unchanged", got)
	}
}

// TestLocateDecomposedName: on macOS a name with a decomposed accent is the
// composed one that git tracks.
func TestLocateDecomposedName(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("git composes names on macOS only")
	}
	const (
		day        = "2026-10-01"
		composed   = "\xc3\xa9.md"
		decomposed = "e\xcc\x81.md"
	)
	base := t.TempDir()
	repo, linked := filepath.Join(base, "repo"), filepath.Join(base, "linked")
	gitOn(t, base, day, "init", "--quiet", "-b", "main", repo)
	testutil.WriteFile(t, repo, "keep.md", "keep\n")
	testutil.WriteFile(t, repo, composed, "x\n")
	gitOn(t, repo, day, "add", "-A")
	gitOn(t, repo, day, "commit", "--quiet", "-m", "v1")
	gitOn(t, repo, day, "worktree", "add", "--quiet", "-b", "garden", linked)
	gitOn(t, linked, day, "rm", "--quiet", composed)
	gitOn(t, linked, day, "commit", "--quiet", "-m", "drop")
	ref := Ref{Path: filepath.Join(linked, decomposed)}
	if got := NewProber().Locate(context.Background(), ref); got != ref {
		t.Errorf("%+v, want it unchanged: the main work tree tracks the file", got)
	}
}
