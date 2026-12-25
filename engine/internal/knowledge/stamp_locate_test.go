package knowledge

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/gitenv"
	"github.com/zbmowrey/strata/engine/internal/srcref"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestStampLocatedFile: a cited file that a linked worktree lacks but the main
// work tree holds untracked is stamped with the hash of that file, the one the
// garden's drift check reads.
func TestStampLocatedFile(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	base := t.TempDir()
	repo, linked := filepath.Join(base, "repo"), filepath.Join(base, "linked")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(context.Background(), "git", args...)
		cmd.Dir = base
		cmd.Env = append(gitenv.Clean(os.Environ()), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "--quiet", "-b", "main", repo)
	git("-C", repo, "commit", "--quiet", "--allow-empty", "-m", "v1")
	git("-C", repo, "worktree", "add", "--quiet", "-b", "garden", linked)
	testutil.WriteFile(t, repo, "state/result.md", "result\n")

	ref := filepath.ToSlash(filepath.Join(linked, "state", "result.md"))
	rel := stampDoc(t, dir, "stamp-located", "sources:\n  - { kind: file, ref: \""+ref+"\", at: 2026-10-01 }\n")
	if res := stamp(t, s, StampInput{IDs: []string{"stamp-located"}}); res.Stamped != 1 || len(res.Details) != 0 {
		t.Fatalf("stamp: %+v", res)
	}
	if got, want := read(t, dir, rel), "hash: \""+srcref.HashBytes([]byte("result\n"))+"\""; !strings.Contains(got, want) {
		t.Errorf("want %s in:\n%s", want, got)
	}
}
