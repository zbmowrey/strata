package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/harness"
	"github.com/zbmowrey/strata/engine/internal/setup"
)

func TestRunReportsTheSession(t *testing.T) {
	t.Parallel()
	bin := filepath.Join(t.TempDir(), "claude")
	script := `#!/bin/sh
echo '{"type":"system","subtype":"init","model":"m1"}'
echo 'not json'
echo '{"type":"assistant","message":{"content":[{"type":"text","text":"working"},{"type":"tool_use","name":"mcp__strata__strata_search","input":{"query":"q"}}]}}'
echo '{"type":"assistant","parent_tool_use_id":"t1","message":{"model":"sub","content":[{"type":"text","text":"inner"},{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}'
echo '{"type":"result","subtype":"error_max_turns","total_cost_usd":0.5,"num_turns":3,"is_error":true}'
printf 'one\ntwo\nthree\nfour\n' >&2
exit 1
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	tr, err := Runner{Exec: Exec(bin)}.Run(context.Background(), harness.Request{Dir: t.TempDir(), Env: os.Environ()})
	if err == nil || !strings.HasSuffix(err.Error(), "one / two / three") {
		t.Fatalf("error %v", err)
	}
	if tr.Model != "m1" || tr.Answer != "working" || tr.Result != "error_max_turns" || tr.CostUSD != 0.5 || tr.Turns != 3 || !tr.IsError || len(tr.Calls) != 2 {
		t.Fatalf("trace %+v", tr)
	}
	if c := tr.Calls[0]; c.Name != "strata_search" || c.Native != "mcp__strata__strata_search" || c.Sub || c.Input["query"] != "q" {
		t.Fatalf("model tool %+v", c)
	}
	if c := tr.Calls[1]; c.Name != "Bash" || c.Native != "" || !c.Sub {
		t.Fatalf("subagent call %+v", c)
	}
}

func TestRunDefaultsToClaudeOnPath(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	tr, err := Runner{}.Run(context.Background(), harness.Request{Dir: t.TempDir()})
	if tr == nil || err == nil || !strings.Contains(err.Error(), `"claude"`) {
		t.Fatalf("%+v %v", tr, err)
	}
}

func TestAllowedToolsFollowTheRights(t *testing.T) {
	t.Parallel()
	got := allowedTools(harness.Rights{Read: true, Run: []string{"git"}})
	want := []string{"Read", "Glob", "Grep", "Agent", "Skill", "Bash(git:*)", "mcp__strata__strata_search", "mcp__strata__strata_show"}
	if !slices.Equal(got, want) {
		t.Fatalf("read only: %q", got)
	}
	if got := allowedTools(harness.Rights{Edit: true}); !slices.Equal(got, []string{"Write", "Edit", "MultiEdit", "Agent", "Skill"}) {
		t.Fatalf("edit only: %q", got)
	}
}

func TestSetupWiresClaudeCode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := (Runner{}).Setup(context.Background(), dir, setup.Options{}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"CLAUDE.md", ".claude/settings.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}
