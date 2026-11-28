package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const newShard = "---\nid: fresh-claim\ntitle: Fresh\nsummary: A fresh claim.\ntype: fact\ntags: [testing]\nstatus: active\ntrust: inferred\ncreated: 2026-11-07\nupdated: 2026-11-07\n---\nBody.\n"

func bashPayload(t *testing.T, root, session, command, stdout string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"session_id": session, "cwd": root, "hook_event_name": "PostToolUse", "tool_name": "Bash",
		"tool_input": map[string]string{"command": command}, "tool_response": map[string]any{"stdout": stdout, "stderr": ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSessionStartMakesStateAuthoritative(t *testing.T) {
	t.Parallel()
	root := fixture(t)
	if _, known := OwnWork(root, "e7fb1a7c-8d1d-4c52-acac-a957e213986a"); known {
		t.Fatal("state before session start")
	}
	run(t, "session-start", payload(t, "session-start", root), Env{})
	own, known := OwnWork(root, "e7fb1a7c-8d1d-4c52-acac-a957e213986a")
	if !known || len(own) != 0 {
		t.Fatalf("after session start: %v %v", own, known)
	}
	if st := loadState(root, "e7fb1a7c-8d1d-4c52-acac-a957e213986a"); st.Started != "2026-11-07T12:00:00Z" {
		t.Fatalf("started %q", st.Started)
	}
	if _, known := OwnWork(root, ""); known {
		t.Fatal("no session id is never known")
	}
	// No session id: nothing recorded.
	run(t, "session-start", `{"cwd":"`+root+`"}`, Env{})
	if _, err := os.Stat(statePath(root, "")); !os.IsNotExist(err) {
		t.Fatal("state written without a session id")
	}
}

func TestPostEditRecordsOwnWork(t *testing.T) {
	t.Parallel()
	root := fixture(t)
	for _, rel := range []string{"knowledge/testing/pytest/fresh-claim.md", "knowledge/_hubs/hub-testing.md", "app/db.py", "knowledge/_inbox/x.md", "knowledge/assets/pic.png"} {
		testutil.WriteFile(t, root, rel, newShard)
		stdin := `{"session_id":"own","cwd":"` + root + `","tool_input":{"file_path":"` + filepath.Join(root, rel) + `"}}`
		run(t, "post-edit", stdin, Env{Gates: fakeGates(0, "")})
	}
	own, known := OwnWork(root, "own")
	if want := []string{"knowledge/_inbox/x.md", "knowledge/testing/pytest/fresh-claim.md"}; !known || !slices.Equal(own, want) {
		t.Fatalf("own work %v (%v), want %v", own, known, want)
	}
}

func TestPostBashRecordsPrintedKnowledge(t *testing.T) {
	t.Parallel()
	root := fixture(t)
	cases := []struct{ cmd, stdout string }{
		{"strata new shard testing/pytest/fresh-claim --type fact", "knowledge/testing/pytest/fresh-claim.md\n"},
		{"strata capture \"x\"", "knowledge/_inbox/20261107-120000-x.md\nrelated: jwt-clock-skew  JWT clock skew\nfile before you stop: strata file knowledge/_inbox/20261107-120000-x.md --into <id>\n"},
		{"strata file knowledge/_inbox/y.md --into merged", "knowledge/_hubs/hub-api.md\nknowledge/api/http/merged.md\nknowledge/_inbox/y.md\n"},
		{"strata mv a b", "knowledge/_hubs/hub-api.md\nknowledge/api/auth/b.md\nknowledge/api/http/linker.md\n"},
		{"strata archive old", "knowledge/_archive/api/auth/old.md\n"},
		{"strata new script tooling/x", "scripts/tooling/x/script.yaml\n"},
		{"strata search x", "knowledge/api/auth/should-not-count.md\n"},
		{"strata supersede a b", "not a path\n../knowledge/x.md\nknowledge/../etc/x.md\n"},
	}
	for _, c := range cases {
		if r := run(t, "post-bash", bashPayload(t, root, "pb", c.cmd, c.stdout), Env{}); r.code != 0 || r.out != "" {
			t.Fatalf("%s: %+v", c.cmd, r)
		}
	}
	own, _ := OwnWork(root, "pb")
	want := []string{
		"knowledge/_archive/api/auth/old.md", "knowledge/_inbox/20261107-120000-x.md", "knowledge/_inbox/y.md", "knowledge/api/auth/b.md",
		"knowledge/api/http/linker.md", "knowledge/api/http/merged.md", "knowledge/testing/pytest/fresh-claim.md",
	}
	if !slices.Equal(own, want) {
		t.Fatalf("own work %v, want %v", own, want)
	}
	if st := loadState(root, "pb"); st.StrataSearch != 1 || !st.Captured || !st.Corrections {
		t.Fatalf("state %+v", st)
	}
}

// TestStopScopeAndHubs: the stop hook regenerates hubs for own-work shards
// and hands the gates the session's own-work scope.
func TestStopScopeAndHubs(t *testing.T) {
	t.Parallel()
	root := fixture(t)
	var got GateRequest
	gates := func(_ context.Context, _ *config.Instance, req GateRequest) (GateResult, error) {
		got = req
		return GateResult{}, nil
	}
	stop := `{"session_id":"st","cwd":"` + root + `","hook_event_name":"Stop"}`
	run(t, "stop", stop, Env{Gates: gates})
	if got.Stage != "stop" || got.Scope.OwnKnown || got.Scope.Session != "st" {
		t.Fatalf("no state: %+v", got)
	}
	hub := filepath.Join(root, "knowledge", "_hubs", "hub-testing.md")
	if _, err := os.Stat(hub); !os.IsNotExist(err) {
		t.Fatal("hubs written without own work")
	}
	rel := testutil.WriteFile(t, root, "knowledge/testing/pytest/fresh-claim.md", newShard)
	run(t, "post-edit", `{"session_id":"st","cwd":"`+root+`","tool_input":{"file_path":"`+rel+`"}}`, Env{Gates: fakeGates(0, "")})
	r := run(t, "stop", stop, Env{Gates: gates})
	if r.code != 0 || r.err != "" {
		t.Fatalf("stop: %+v", r)
	}
	if !got.Scope.OwnKnown || !slices.Equal(got.Scope.Own, []string{"knowledge/testing/pytest/fresh-claim.md"}) {
		t.Fatalf("scope %+v", got.Scope)
	}
	raw, err := os.ReadFile(hub) //nolint:gosec // G304: test fixture path
	if err != nil || !strings.Contains(string(raw), "[[fresh-claim]] — A fresh claim.") {
		t.Fatalf("hub not regenerated: %v\n%s", err, raw)
	}
}

func TestStopHubFailureDoesNotSkipGates(t *testing.T) {
	t.Parallel()
	root := fixture(t)
	testutil.WriteFile(t, root, "knowledge/_hubs", "not a directory\n")
	if err := update(root, "hf", func(s *State) { s.markKnowledge("knowledge/testing/pytest/fresh-claim.md") }); err != nil {
		t.Fatal(err)
	}
	r := run(t, "stop", `{"session_id":"hf","cwd":"`+root+`"}`, Env{Gates: fakeGates(1, "h")})
	if !strings.Contains(r.err, "hubs not regenerated") || !strings.Contains(r.out, `"decision":"block"`) {
		t.Fatalf("out %q err %q", r.out, r.err)
	}
}
