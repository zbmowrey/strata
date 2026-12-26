package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/hooks"
	"github.com/zbmowrey/strata/engine/internal/lint"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const wtInbox = "---\ntype: fact\ncaptured: 2026-11-07T12:00:00Z\nsession: other\nproject: _adhoc\nsources: []\n---\nA capture.\n"

// lintInstance is instance-basic in a git repository with only the
// strata-lint gate.
func lintInstance(t *testing.T) string {
	t.Helper()
	dir := testutil.CopyFixture(t, "instance-basic")
	testutil.WriteFile(t, dir, ".strata/gates.toml", "[[gate]]\nid = \"strata-lint\"\nbuiltin = \"strata-lint\"\napplies_to = [\"knowledge/**/*.md\"]\nstages = [\"edit\", \"stop\", \"commit\", \"ci\"]\n")
	testutil.WriteFile(t, dir, ".gitignore", ".strata/cache/\n.strata/index.db*\n.strata/*.lock\n.strata/telemetry/\n.strata/session/\n")
	git(t, dir, "init", "-q")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...) //nolint:noctx // G204: test git setup
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// TestCheckStagedInbox: at commit, a newly added inbox item blocks until it
// is filed or deferred; an already committed one only advises.
func TestCheckStagedInbox(t *testing.T) {
	t.Parallel()
	dir := lintInstance(t)
	const item = "knowledge/_inbox/20261107-120000-a-capture.md"
	testutil.WriteFile(t, dir, item, wtInbox)
	git(t, dir, "add", item)
	out, _, code := run(t, "--root", dir, "check", "--staged")
	if code != fail.Blocking || !strings.Contains(out, "strata-lint/inbox/unfiled") || !strings.Contains(out, "newly added") {
		t.Fatalf("added item: %d %q", code, out)
	}
	testutil.WriteFile(t, dir, item, strings.Replace(wtInbox, "sources: []\n", "sources: []\ndeferred: waits for the owner\n", 1))
	git(t, dir, "add", item)
	if out, _, code = run(t, "--root", dir, "check", "--staged"); code != 0 {
		t.Fatalf("deferred item: %d %q", code, out)
	}
	git(t, dir, "commit", "-q", "-m", "capture")
	testutil.WriteFile(t, dir, item, wtInbox+"More.\n")
	git(t, dir, "add", item)
	if out, _, code = run(t, "--root", dir, "check", "--staged"); code != 0 || !strings.Contains(out, "inbox/unfiled") {
		t.Fatalf("modified item: %d %q", code, out)
	}
}

// TestCheckUsesSessionOwnWork: `strata check` in a session with hook state
// blocks only on the session's own work (docs/spec/14 §2).
func TestCheckUsesSessionOwnWork(t *testing.T) {
	dir := lintInstance(t)
	const shard = "knowledge/testing/pytest/fresh-orphan.md"
	testutil.WriteFile(t, dir, shard, "---\nid: fresh-orphan\ntitle: Fresh\nsummary: Nothing links here.\ntype: fact\ntags: [testing]\nstatus: active\ntrust: inferred\ncreated: 2026-11-07\nupdated: 2026-11-07\n---\nBody.\n")
	t.Setenv("STRATA_SESSION", "cs")
	// Without session state every changed file is own work.
	if out, _, code := run(t, "--root", dir, "check"); code != fail.Blocking || !strings.Contains(out, "link/orphan") {
		t.Fatalf("fallback: %d %q", code, out)
	}
	// Another session's work only advises.
	testutil.WriteFile(t, dir, ".strata/session/cs.json", `{"started":"2026-11-07T12:00:00Z"}`)
	if out, _, code := run(t, "--root", dir, "check"); code != 0 || !strings.Contains(out, "link/orphan") {
		t.Fatalf("other work: %d %q", code, out)
	}
	testutil.WriteFile(t, dir, ".strata/session/cs.json", `{"knowledge":["`+shard+`"]}`)
	if out, _, code := run(t, "--root", dir, "check"); code != fail.Blocking {
		t.Fatalf("own work: %d %q", code, out)
	}
}

// TestHookGatesReportBlocked: the stop hook's gate adapter returns the
// blocking findings with gate, rule and file, which the lapse record needs.
func TestHookGatesReportBlocked(t *testing.T) {
	t.Parallel()
	dir := lintInstance(t)
	const rel = "knowledge/testing/ci/lonely-claim.md"
	testutil.WriteFile(t, dir, rel, "---\nid: lonely-claim\ntitle: A lonely claim\nsummary: Nothing links here.\ntype: fact\ntags: [testing]\nstatus: active\ntrust: inferred\ncreated: 2026-11-07\nupdated: 2026-11-07\n---\nA claim nobody links to.\n")
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	gr, err := runHookGates(context.Background(), inst, hooks.GateRequest{Stage: lint.StageStop})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, b := range gr.Blocked {
		found = found || b == hooks.Blocked{Gate: "strata-lint", Rule: lint.RuleOrphan, File: rel}
	}
	if gr.Blocking == 0 || !found || gr.Rules["strata-lint/"+lint.RuleOrphan] == 0 {
		t.Fatalf("hook gate result: %+v", gr)
	}
}

// TestHookGatesNotYours: a blocking finding in a file another session
// changed last is returned as not yours and does not block; the same
// finding blocks when the file is not in the map.
func TestHookGatesNotYours(t *testing.T) {
	t.Parallel()
	dir := lintInstance(t)
	const rel = "knowledge/testing/ci/broken.md"
	testutil.WriteFile(t, dir, rel, "---\nid: broken\n---\nno title\n")
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	gr, err := runHookGates(context.Background(), inst, hooks.GateRequest{Stage: lint.StageStop, NotYours: map[string]string{rel: "owner"}})
	if err != nil {
		t.Fatal(err)
	}
	if gr.Blocking != 0 || gr.Report != "" || len(gr.NotYours) == 0 || gr.NotYours[0].File != rel || gr.NotYours[0].Session != "owner" {
		t.Fatalf("not yours: %+v", gr)
	}
	gr, err = runHookGates(context.Background(), inst, hooks.GateRequest{Stage: lint.StageStop, NotYours: map[string]string{"knowledge/other.md": "owner"}})
	if err != nil {
		t.Fatal(err)
	}
	if gr.Blocking == 0 || len(gr.NotYours) != 0 {
		t.Fatalf("own file: %+v", gr)
	}
}

// Exercise the gitleaks parser and stop attribution without a live credential
// or an external scanner dependency.
func TestSecretStopOwnership(t *testing.T) {
	t.Parallel()
	dir := lintInstance(t)
	const rel = "conductor/.state/tasks/ERG-123/1/git.json"
	testutil.WriteFile(t, dir, ".strata/gates.toml", `
[[gate]]
id = "secrets-changed"
stages = ["stop", "commit"]
scope = "file"
applies_to = ["**/*.json"]
cmd = ["sh", "scan.sh", "{targets}"]
parser = "gitleaks-json"
`)
	testutil.WriteFile(t, dir, "scan.sh", `if grep -q PLANTED_MARKER "$1"; then
 printf '[{"RuleID":"fixture","File":"%s","StartLine":1}]' "$1"
else
 echo '[]'
fi
`)
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	claim := func(id string) {
		t.Helper()
		state := hooks.State{Files: map[string]hooks.Claim{rel: {Via: hooks.ViaBash, FP: hooks.Fingerprint(dir, rel)}}}
		b, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		testutil.WriteFile(t, dir, hooks.SessionDir+"/"+id+".json", string(b))
	}
	check := func(stage, id, advisory string) {
		t.Helper()
		req := hooks.GateRequest{Stage: stage, Paths: []string{rel}, NotYours: hooks.NotYours(dir, id)}
		gr, err := runHookGates(t.Context(), inst, req)
		if err != nil {
			t.Fatal(err)
		}
		if advisory == "" {
			if gr.Blocking != 1 || gr.Rules["secrets-changed/fixture"] != 1 || len(gr.NotYours) != 0 {
				t.Fatalf("%s %s should block: %+v", stage, id, gr)
			}
		} else if gr.Blocking != 0 || len(gr.NotYours) != 1 || gr.NotYours[0].Session != advisory {
			t.Fatalf("%s %s should advise: %+v", stage, id, gr)
		}
	}
	testutil.WriteFile(t, dir, rel, "partial output")
	claim("observer")
	testutil.WriteFile(t, dir, rel, "PLANTED_MARKER")
	check(lint.StageStop, "observer", "")
	claim("writer")
	check(lint.StageStop, "writer", "")
	check(lint.StageStop, "observer", "writer")
	check(lint.StageStop, "bystander", "writer")
	check(lint.StageCommit, "observer", "")
	claim("observer")
	check(lint.StageStop, "observer", "")
	check(lint.StageStop, "writer", "")
	testutil.WriteFile(t, dir, rel, "PLANTED_MARKER changed outside hooks")
	check(lint.StageStop, "bystander", "")
}
