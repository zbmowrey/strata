package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// gitFixture is instance-basic committed to a git repository, with
// .strata/ ignored as in an initialized instance.
func gitFixture(t *testing.T) string {
	t.Helper()
	root := fixture(t)
	testutil.WriteFile(t, root, ".gitignore", ".strata/session/\n.strata/telemetry/\n.strata/cache/\n.strata/index.db*\n.strata/*.lock\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", args...) //nolint:noctx // the git setup of a test needs no context
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return root
}

func bashCall(t *testing.T, root, session, id, command string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"session_id": session, "cwd": root, "tool_name": "Bash", "tool_use_id": id,
		"tool_input": map[string]string{"command": command}, "tool_response": map[string]any{"stdout": "", "stderr": ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func editCall(root, session, rel string) string {
	return `{"session_id":"` + session + `","cwd":"` + root + `","tool_name":"Edit","tool_input":{"file_path":"` + filepath.Join(root, rel) + `"}}`
}

// TestBashClaimsWhatTheCommandChanged: post-bash claims the files whose
// fingerprint changed between pre-bash and post-bash, not files that were
// already dirty and untouched.
func TestBashClaimsWhatTheCommandChanged(t *testing.T) {
	t.Parallel()
	root := gitFixture(t)
	testutil.WriteFile(t, root, "app/old.py", "dirty before the command\n")
	call := bashCall(t, root, "b", "toolu_1", "python gen.py")
	if r := run(t, "pre-bash", call, Env{}); r.code != 0 || r.out != "" || r.err != "" {
		t.Fatalf("pre-bash: %+v", r)
	}
	testutil.WriteFile(t, root, "app/new.py", "made by the command\n")
	testutil.WriteFile(t, root, "knowledge/testing/pytest/fresh-claim.md", newShard)
	if r := run(t, "post-bash", call, Env{}); r.code != 0 || r.out != "" || r.err != "" {
		t.Fatalf("post-bash: %+v", r)
	}
	st := loadState(root, "b")
	for _, rel := range []string{"app/new.py", "knowledge/testing/pytest/fresh-claim.md"} {
		if c, ok := st.Files[rel]; !ok || c.Via != ViaBash || c.FP != Fingerprint(root, rel) {
			t.Fatalf("%s not claimed: %+v", rel, st.Files)
		}
	}
	if _, ok := st.Files["app/old.py"]; ok {
		t.Fatalf("pre-existing change claimed: %+v", st.Files)
	}
	if _, err := os.Stat(snapPath(root, "b", "toolu_1")); !os.IsNotExist(err) {
		t.Fatal("snapshot left behind")
	}
	// Without a pre-bash snapshot nothing is attributed.
	testutil.WriteFile(t, root, "app/later.py", "x\n")
	run(t, "post-bash", bashCall(t, root, "b", "toolu_2", "true"), Env{})
	if _, ok := loadState(root, "b").Files["app/later.py"]; ok {
		t.Fatal("claimed without a snapshot")
	}
}

// TestBashLeavesOtherSessionsEdits: a file another session's Edit wrote
// while this session's command ran is that session's, not this one's.
func TestBashLeavesOtherSessionsEdits(t *testing.T) {
	t.Parallel()
	root := gitFixture(t)
	call := bashCall(t, root, "b", "toolu_1", "go test ./...")
	run(t, "pre-bash", call, Env{})
	testutil.WriteFile(t, root, "app/theirs.py", "edited elsewhere\n")
	run(t, "post-edit", editCall(root, "e", "app/theirs.py"), Env{Gates: fakeGates(0, "")})
	testutil.WriteFile(t, root, "app/mine.py", "written by the command\n")
	run(t, "post-bash", call, Env{})
	st := loadState(root, "b")
	if _, ok := st.Files["app/theirs.py"]; ok {
		t.Fatalf("claimed another session's edit: %+v", st.Files)
	}
	if _, ok := st.Files["app/mine.py"]; !ok {
		t.Fatalf("own write not claimed: %+v", st.Files)
	}
}

func TestPreBashOutsideGit(t *testing.T) {
	t.Parallel()
	root := fixture(t)
	if r := run(t, "pre-bash", bashCall(t, root, "n", "toolu_1", "ls"), Env{}); r.code != 0 || r.err != "" {
		t.Fatalf("pre-bash outside git: %+v", r)
	}
	if r := run(t, "pre-bash", bashCall(t, root, "", "toolu_1", "ls"), Env{}); r.code != 0 || r.err != "" {
		t.Fatalf("pre-bash without session: %+v", r)
	}
}

// TestNotYours: a current claim by another session makes a file not yours;
// your own claim, a stale claim or no claim keeps it yours.
func TestNotYours(t *testing.T) {
	t.Parallel()
	root := fixture(t)
	for _, rel := range []string{"app/a.py", "app/shared.py", "app/stale.py"} {
		testutil.WriteFile(t, root, rel, "v1\n")
		run(t, "post-edit", editCall(root, "a", rel), Env{Gates: fakeGates(0, "")})
	}
	testutil.WriteFile(t, root, "app/shared.py", "v2 by b\n")
	run(t, "post-edit", editCall(root, "b", "app/shared.py"), Env{Gates: fakeGates(0, "")})
	testutil.WriteFile(t, root, "app/stale.py", "changed later by something unhooked\n")
	got := NotYours(root, "b")
	if len(got) != 1 || got["app/a.py"] != "a" {
		t.Fatalf("not yours for b: %v", got)
	}
	// For a, shared.py is b's (b wrote it last); a's own files are a's.
	if got := NotYours(root, "a"); len(got) != 0 {
		t.Fatalf("not yours for a: %v (a claimed shared.py too)", got)
	}
	if got := NotYours(root, "c"); len(got) != 2 || got["app/a.py"] != "a" || got["app/shared.py"] != "b" {
		t.Fatalf("not yours for c: %v", got)
	}
	if got := NotYours(root, ""); len(got) != 0 {
		t.Fatalf("no session: %v", got)
	}
}

// TestNotYoursStaleBash: another session's current claim displaces a stale
// Bash claim, but not one on a file this session also edited directly or
// recorded as its own knowledge.
func TestNotYoursStaleBash(t *testing.T) {
	t.Parallel()
	root := fixture(t)
	for _, rel := range []string{"app/seen.py", "app/edited.py", "app/known.md"} {
		testutil.WriteFile(t, root, rel, "final\n")
		if err := update(root, "b", func(s *State) { s.claim(rel, Fingerprint(root, rel), ViaBash) }); err != nil {
			t.Fatal(err)
		}
		if err := update(root, "a", func(s *State) { s.claim(rel, "1:1", ViaBash) }); err != nil {
			t.Fatal(err)
		}
	}
	if err := update(root, "a", func(s *State) { s.markEdited("app/edited.py"); s.markKnowledge("app/known.md") }); err != nil {
		t.Fatal(err)
	}
	if got := NotYours(root, "a"); len(got) != 1 || got["app/seen.py"] != "b" {
		t.Fatalf("not yours for a: %v", got)
	}
}

// TestNotYoursLegacyState: a state without file claims (an older strata)
// still owns its edited paths while it was saved after their last write.
func TestNotYoursLegacyState(t *testing.T) {
	t.Parallel()
	root := fixture(t)
	testutil.WriteFile(t, root, "app/l.py", "x\n")
	testutil.WriteFile(t, root, "app/touched.py", "x\n")
	testutil.WriteFile(t, root, ".strata/session/old.json", `{"edited":["app/l.py","app/touched.py"],"knowledge":["knowledge/gone.md"]}`)
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(root, "app", "touched.py"), future, future); err != nil {
		t.Fatal(err)
	}
	if got := NotYours(root, "me"); len(got) != 1 || got["app/l.py"] != "old" {
		t.Fatalf("legacy: %v", got)
	}
}

// TestStopNotYours: the stop hook hands the gates the not-yours map, never
// blocks on not-yours findings and shows them as an advisory.
func TestStopNotYours(t *testing.T) {
	t.Parallel()
	root := fixture(t)
	testutil.WriteFile(t, root, "scripts/x/script.yaml", "id: TODO\n")
	run(t, "post-edit", editCall(root, "owner-session-1", "scripts/x/script.yaml"), Env{Gates: fakeGates(0, "")})
	var got GateRequest
	nb := []Blocked{{Gate: "strata-lint", Rule: "script/placeholder", File: "scripts/x/script.yaml", Session: "owner-session-1"}}
	gates := func(blocking int) Gates {
		return func(_ context.Context, _ *config.Instance, req GateRequest) (GateResult, error) {
			got = req
			if blocking == 0 {
				return GateResult{NotYours: nb}, nil
			}
			return GateResult{Blocking: blocking, Hash: "h", Report: "strata gates ✗ own findings\n", NotYours: nb}, nil
		}
	}
	stop := `{"session_id":"other","cwd":"` + root + `"}`
	r := run(t, "stop", stop, Env{Gates: gates(0)})
	if got.NotYours["scripts/x/script.yaml"] != "owner-session-1" {
		t.Fatalf("request: %+v", got.NotYours)
	}
	if r.code != 0 || strings.Contains(r.out, `"decision"`) || !strings.Contains(r.out, "systemMessage") ||
		!strings.Contains(r.out, "not yours") || !strings.Contains(r.out, "(session owner-se)") {
		t.Fatalf("clean stop with advisory: %+v", r)
	}
	r = run(t, "stop", stop, Env{Gates: gates(1)})
	if !strings.Contains(r.out, `"decision":"block"`) || !strings.Contains(r.out, "own findings") || !strings.Contains(r.out, "not yours") {
		t.Fatalf("blocked stop with advisory: %+v", r)
	}
}

func TestNotYoursReportBounded(t *testing.T) {
	t.Parallel()
	var bs []Blocked
	for i := range maxNotYoursLines + 3 {
		bs = append(bs, Blocked{Gate: "g", Rule: "a", File: fmt.Sprint("f", i), Session: "s"}, Blocked{Gate: "g", Rule: "b", File: fmt.Sprint("f", i), Session: "s"}, Blocked{Gate: "g", Rule: "b", File: fmt.Sprint("f", i), Session: "s"})
	}
	out := notYoursReport(bs)
	if !strings.Contains(out, "… and 3 more files") || !strings.Contains(out, "33 findings in files changed by 1 other session") || !strings.Contains(out, "  f0  g/a, g/b  (session s)") {
		t.Fatalf("report:\n%s", out)
	}
}
