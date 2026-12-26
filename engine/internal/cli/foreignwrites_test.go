package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/telemetry"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// hookCall runs one hook of a session through the CLI.
func hookCall(t *testing.T, root, event, session, tool string, input map[string]string) {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"session_id": session, "cwd": root, "tool_name": tool, "tool_use_id": "toolu_" + session,
		"tool_input": input, "tool_response": map[string]any{"stdout": "", "stderr": ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := Main([]string{"--root", root, "hook", event}, Streams{In: bytes.NewReader(b), Out: &out, Err: &errb}); code != 0 {
		t.Fatalf("hook %s: %d %s%s", event, code, out.String(), errb.String())
	}
}

func hookEdit(t *testing.T, root, session, rel string) {
	t.Helper()
	hookCall(t, root, "post-edit", session, "Edit", map[string]string{"file_path": filepath.Join(root, rel)})
}

// sharedTree is a git checkout with one writes-local script, slow, that
// waits until the test has played the other session, then runs tail.
func sharedTree(t *testing.T, tail string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	testutil.WriteFile(t, root, ".strata/config.toml", "")
	testutil.WriteFile(t, root, "scripts/t/slow/script.yaml", "id: slow\nruntime: bash\nentry: run.sh\nstatus: active\ntimeout: 30s\nside_effect: writes-local\nwrites: [\"out/**\"]\n")
	testutil.WriteFile(t, root, "scripts/t/slow/run.sh", "touch .strata/started\nwhile [ ! -e .strata/go ]; do sleep 0.02; done\n"+tail+"\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "init"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return root
}

// runSlow runs slow and calls meanwhile once the script has started.
func runSlow(t *testing.T, root string, meanwhile func(), flags ...string) (stdout, stderr string, code int) {
	t.Helper()
	type result struct {
		out, err string
		code     int
	}
	done := make(chan result, 1)
	go func() {
		var out, errb bytes.Buffer
		c := Main(append([]string{"--root", root, "run", "slow"}, flags...), Streams{In: strings.NewReader(""), Out: &out, Err: &errb})
		done <- result{out.String(), errb.String(), c}
	}()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(root, ".strata", "started")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("script did not start")
		}
	}
	meanwhile()
	testutil.WriteFile(t, root, ".strata/go", "")
	r := <-done
	return r.out, r.err, r.code
}

// asSession makes id the session that runs strata.
func asSession(t *testing.T, id string) {
	t.Helper()
	for _, k := range telemetry.SessionEnv {
		t.Setenv(k, "")
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", id)
	t.Setenv(NowEnv, "") // the real clock: telemetry and file times are compared
}

// TestRunBesideAnotherSession: two sessions share a checkout; only what the
// script may have written itself fails its run.
func TestRunBesideAnotherSession(t *testing.T) { //nolint:paralleltest // t.Setenv sets the running session
	const theirs, stray = "notes/theirs.md", "stray.txt"
	edit := func(t *testing.T, root string) {
		t.Helper()
		testutil.WriteFile(t, root, theirs, "saved by the other session\n")
		hookEdit(t, root, "other", theirs)
	}
	tests := []struct {
		meanwhile func(t *testing.T, root string)
		name      string
		session   string
		tail      string
		config    string
		has       []string
		hasNot    []string
		code      int
	}{
		{
			name: "foreign edit claim", session: "me", meanwhile: edit, code: 0,
			has: []string{"warning", theirs, "session other"}, hasNot: []string{"outside its declared"},
		},
		{
			name: "foreign edit claim, script fails by itself", session: "me", meanwhile: edit, tail: "exit 7", code: 7,
			has: []string{"warning", theirs, "exited with status 7"}, hasNot: []string{"outside its declared"},
		},
		{
			name: "foreign Bash claim", session: "me", code: 1,
			meanwhile: func(t *testing.T, root string) {
				t.Helper()
				cmd := map[string]string{"command": "make notes"}
				hookCall(t, root, "pre-bash", "other", "Bash", cmd)
				testutil.WriteFile(t, root, theirs, "made by a command\n")
				hookCall(t, root, "post-bash", "other", "Bash", cmd)
			},
			has: []string{"or another session", theirs, "exit code was 0"},
		},
		{
			name: "old claim: the file changed after the edit", session: "me", code: 1,
			meanwhile: func(t *testing.T, root string) {
				t.Helper()
				edit(t, root)
				testutil.WriteFile(t, root, theirs, "written again by someone, longer than before\n")
			},
			has: []string{"or another session", theirs},
		},
		{
			name: "no claim", session: "me", code: 1,
			meanwhile: func(t *testing.T, root string) {
				t.Helper()
				testutil.WriteFile(t, root, theirs, "x\n")
			},
			has: []string{"or another session", theirs},
		},
		{
			name: "the script's own write", session: "me", tail: "echo x > " + stray, code: 1,
			has: []string{"or another session", stray, "exit code was 0"},
		},
		{
			name: "both at once", session: "me", meanwhile: edit, tail: "echo x > " + stray + "; exit 7", code: 1,
			has: []string{"warning", theirs, "session other", "outside its declared", stray, "exit code was 7"},
		},
		{
			name: "the script writes over the edit", session: "me", meanwhile: edit, tail: "echo more >> " + theirs, code: 1,
			has: []string{"or another session", theirs},
		},
		{
			name: "own edit claim", session: "other", meanwhile: edit, code: 1,
			has: []string{"or another session", theirs},
		},
		{
			name: "a session that began during the run, perhaps started by the script", session: "me", code: 1,
			meanwhile: func(t *testing.T, root string) {
				t.Helper()
				testutil.WriteFile(t, root, theirs, "x\n")
				hookEdit(t, root, "child", theirs)
			},
			has: []string{"or another session", theirs},
		},
		{
			name: "a session resumed during the run, perhaps by the script", session: "me", code: 1,
			meanwhile: func(t *testing.T, root string) {
				t.Helper()
				hookCall(t, root, "session-start", "other", "", nil)
				edit(t, root)
			},
			has: []string{"or another session", theirs},
		},
		{
			name: "hook calls without a session id", session: "me", code: 1,
			meanwhile: func(t *testing.T, root string) {
				t.Helper()
				testutil.WriteFile(t, root, theirs, "x\n")
				hookEdit(t, root, "", theirs)
			},
			has: []string{"or another session", theirs},
		},
		{
			name: "telemetry off", session: "me", code: 1,
			meanwhile: func(t *testing.T, root string) {
				t.Helper()
				edit(t, root)
			},
			config: "[telemetry]\nenabled = false\n", has: []string{"or another session", theirs},
		},
		{name: "running session unknown", session: "", meanwhile: edit, code: 1, has: []string{"or another session", theirs}},
		{name: "running session without hook state", session: "ghost", meanwhile: edit, code: 1, has: []string{"or another session", theirs}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := sharedTree(t, tc.tail)
			testutil.WriteFile(t, root, ".strata/config.toml", tc.config)
			asSession(t, tc.session)
			hookEdit(t, root, "", "scripts/t/slow/run.sh") // leaves the shared state of calls without an id
			for _, s := range []string{"me", "other"} {
				hookCall(t, root, "session-start", s, "", nil)
			}
			_, errOut, code := runSlow(t, root, func() {
				if tc.meanwhile != nil {
					tc.meanwhile(t, root)
				}
			})
			if code != tc.code {
				t.Errorf("exit %d, want %d: %s", code, tc.code, errOut)
			}
			for _, want := range tc.has {
				if !strings.Contains(errOut, want) {
					t.Errorf("stderr lacks %q: %s", want, errOut)
				}
			}
			for _, not := range tc.hasNot {
				if strings.Contains(errOut, not) {
					t.Errorf("stderr has %q: %s", not, errOut)
				}
			}
		})
	}
}

// TestRunViolationJSON: the error object carries the undeclared paths, the
// other sessions' paths and the script's own exit code.
func TestRunViolationJSON(t *testing.T) { //nolint:paralleltest // t.Setenv sets the running session
	root := sharedTree(t, "echo x > stray.txt; exit 7")
	asSession(t, "me")
	for _, s := range []string{"me", "other"} {
		hookCall(t, root, "session-start", s, "", nil)
	}
	out, _, code := runSlow(t, root, func() {
		testutil.WriteFile(t, root, "theirs.md", "x\n")
		hookEdit(t, root, "other", "theirs.md")
	}, "--format", "json")
	var got struct {
		Error struct {
			OtherSessions map[string]string `json:"other_sessions"`
			ScriptExit    *int              `json:"script_exit"`
			Undeclared    []string          `json:"undeclared"`
			Code          int               `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	e := got.Error
	if code != 1 || e.Code != 1 || e.ScriptExit == nil || *e.ScriptExit != 7 || len(e.Undeclared) != 1 || e.Undeclared[0] != "stray.txt" || e.OtherSessions["theirs.md"] != "other" {
		t.Fatalf("exit %d, %s", code, out)
	}
}
