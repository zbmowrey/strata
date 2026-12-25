package garden

import (
	"path/filepath"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/srcref"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestSourceDriftInWorktree: a garden worktree reads a cited file that only the
// main work tree holds, untracked, and reports it as gone only when it is.
func TestSourceDriftInWorktree(t *testing.T) {
	t.Parallel()
	const day = "2026-10-01"
	root := testutil.CopyFixture(t, "instance-basic")
	k := "knowledge/infra/drift/"
	h := srcref.HashBytes([]byte("result\n"))
	testutil.WriteFile(t, root, k+"untracked.md", hashShardDoc("untracked", [3]string{"state/result.txt", "2026-10-15", h}))
	testutil.WriteFile(t, root, k+"gone.md", hashShardDoc("gone", [3]string{"state/none.txt", "2026-10-15", h}))
	gitOn(t, root, day, "init", "--quiet", "-b", "main")
	gitOn(t, root, day, "add", "-A")
	gitOn(t, root, day, "commit", "--quiet", "-m", "v1")
	linked := filepath.Join(t.TempDir(), "linked")
	gitOn(t, root, day, "worktree", "add", "--quiet", "-b", "garden", linked)
	file := testutil.WriteFile(t, root, "state/result.txt", "result\n")

	inst, err := config.Open(linked, "")
	if err != nil {
		t.Fatal(err)
	}
	got := driftTasks(t, inst)
	if _, ok := got["untracked"]; ok {
		t.Errorf("an unchanged file of the main work tree: %v", got["untracked"].Evidence)
	}
	if s := driftSrc(t, got["gone"]); s["via"] != viaMissing || s["read"] != nil {
		t.Errorf("a file that is nowhere: %v", s)
	}

	testutil.WriteFile(t, root, "state/result.txt", "changed\n")
	s := driftSrc(t, driftTasks(t, inst)["untracked"])
	read, _ := s["read"].(string)
	want, err := filepath.EvalSymlinks(file)
	if err != nil {
		t.Fatal(err)
	}
	if s["via"] != viaHash || read != want {
		t.Errorf("a changed file of the main work tree: %v, want read %s", s, want)
	}
}
