package garden

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const ffItem = "knowledge/_inbox/20261101-120000-retry-budget.md"

// localRepo is gardenRepo without an origin remote and with
// [garden] local_merge = "ff" committed on main.
func localRepo(t *testing.T) *config.Instance {
	t.Helper()
	inst, _ := gardenRepo(t)
	cfg, err := os.ReadFile(inst.Path(".strata", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, inst.Root, ".strata/config.toml", string(cfg)+"local_merge = \"ff\"\n")
	sh(t, inst.Root, "git", "commit", "--quiet", "-am", "opt in to local fast-forward")
	sh(t, inst.Root, "git", "remote", "remove", "origin")
	inst, err = config.Open(inst.Root, "")
	if err != nil || inst.Config.Garden.LocalMerge != LocalMergeFF {
		t.Fatalf("config: %v %+v", err, inst.Config.Garden)
	}
	return inst
}

// gardenWork starts a run and commits the gardener's filing of one item.
func gardenWork(t *testing.T, inst *config.Instance) *StartResult {
	t.Helper()
	res, err := Start(context.Background(), inst, now, Owner{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(res.Worktree, filepath.FromSlash(ffItem))); err != nil {
		t.Fatal(err)
	}
	sh(t, res.Worktree, "git", "commit", "--quiet", "-am", "garden(knowledge): file 1 inbox item")
	return res
}

func lastOutcome(t *testing.T, inst *config.Instance) string {
	t.Helper()
	h, err := ReadHistory(inst)
	if err != nil || len(h) == 0 {
		t.Fatalf("history: %v %v", h, err)
	}
	return h[len(h)-1].Outcome
}

func TestLocalFastForwardCheckedOut(t *testing.T) { //nolint:paralleltest // sets PATH and git identity
	inst := localRepo(t)
	res := gardenWork(t, inst)
	head := sh(t, inst.Root, "git", "rev-parse", res.Branch)
	fin, err := Finish(context.Background(), inst, FinishOptions{Body: "## Garden digest"})
	if err != nil {
		t.Fatal(err)
	}
	if fin.Merged != "main" || fin.Branch != "" || !strings.Contains(fin.Message, "fast-forwarded main") {
		t.Fatalf("finish: %+v", fin)
	}
	if got := sh(t, inst.Root, "git", "rev-parse", "main"); got != head {
		t.Fatalf("main at %s, want the garden head %s", got, head)
	}
	if _, err := os.Stat(inst.Path(filepath.FromSlash(ffItem))); !os.IsNotExist(err) {
		t.Error("the working tree was not updated by the fast-forward")
	}
	if out := sh(t, inst.Root, "git", "status", "--porcelain", "--untracked-files=no"); out != "" {
		t.Errorf("working tree dirty after the fast-forward:\n%s", out)
	}
	if out := sh(t, inst.Root, "git", "branch", "--list", res.Branch); out != "" {
		t.Error("merged garden branch kept")
	}
	if _, err := os.Stat(res.Worktree); !os.IsNotExist(err) {
		t.Error("worktree not removed")
	}
	if got := lastOutcome(t, inst); got != OutcomeLocalFF {
		t.Fatalf("outcome %q", got)
	}
	if h, _ := ReadHistory(inst); func() bool { _, ok := lastFinished(h); return !ok }() {
		t.Error("a local-ff finish must count as finished for garden debt")
	}
}

func TestLocalFastForwardNotCheckedOut(t *testing.T) { //nolint:paralleltest // sets PATH and git identity
	inst := localRepo(t)
	res := gardenWork(t, inst)
	sh(t, inst.Root, "git", "checkout", "--quiet", "-b", "feature")
	head := sh(t, inst.Root, "git", "rev-parse", res.Branch)
	fin, err := Finish(context.Background(), inst, FinishOptions{Body: "d"})
	if err != nil || fin.Merged != "main" {
		t.Fatalf("finish: %+v %v", fin, err)
	}
	if got := sh(t, inst.Root, "git", "rev-parse", "main"); got != head {
		t.Fatalf("main at %s, want %s", got, head)
	}
	if cur := sh(t, inst.Root, "git", "rev-parse", "--abbrev-ref", "HEAD"); cur != "feature" {
		t.Fatalf("the human's checkout moved to %s", cur)
	}
	if _, err := os.Stat(inst.Path(filepath.FromSlash(ffItem))); err != nil {
		t.Error("the human's branch lost a file it still has")
	}
}

func TestLocalFastForwardRefused(t *testing.T) { //nolint:paralleltest // sets PATH and git identity
	for _, tc := range []struct {
		name, want string
		human      func(t *testing.T, inst *config.Instance)
	}{
		{"default branch moved", "moved since the run started", func(t *testing.T, inst *config.Instance) {
			t.Helper()
			testutil.WriteFile(t, inst.Root, "NOTES.md", "human work\n")
			sh(t, inst.Root, "git", "add", "NOTES.md")
			sh(t, inst.Root, "git", "commit", "--quiet", "--no-verify", "-m", "human commit")
		}},
		{"local changes in the way", "local changes", func(t *testing.T, inst *config.Instance) {
			t.Helper()
			testutil.WriteFile(t, inst.Root, ffItem, "edited by the human, not committed\n")
		}},
		{"checked out in another worktree", "checked out in another worktree", func(t *testing.T, inst *config.Instance) {
			t.Helper()
			sh(t, inst.Root, "git", "checkout", "--quiet", "-b", "feature")
			sh(t, inst.Root, "git", "worktree", "add", "--quiet", filepath.Join(t.TempDir(), "other"), "main")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := localRepo(t)
			res := gardenWork(t, inst)
			before := sh(t, inst.Root, "git", "rev-parse", "main")
			tc.human(t, inst)
			moved := sh(t, inst.Root, "git", "rev-parse", "main")
			fin, err := Finish(context.Background(), inst, FinishOptions{Body: "d"})
			if err != nil {
				t.Fatal(err)
			}
			if fin.Merged != "" || fin.Branch != res.Branch || !strings.Contains(fin.Message, tc.want) {
				t.Fatalf("finish: %+v", fin)
			}
			if got := sh(t, inst.Root, "git", "rev-parse", "main"); got != moved || (tc.name != "default branch moved" && got != before) {
				t.Fatalf("main moved to %s", got)
			}
			if out := sh(t, inst.Root, "git", "branch", "--list", res.Branch); out == "" {
				t.Fatal("refused fast-forward dropped the branch")
			}
			if tc.name == "local changes in the way" {
				if b, _ := os.ReadFile(inst.Path(filepath.FromSlash(ffItem))); string(b) != "edited by the human, not committed\n" {
					t.Fatalf("local change lost: %q", b)
				}
			}
			if got := lastOutcome(t, inst); got != OutcomeLocal {
				t.Fatalf("outcome %q", got)
			}
		})
	}
}
