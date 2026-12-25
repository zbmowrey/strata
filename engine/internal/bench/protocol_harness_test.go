package bench

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/harness"
	"github.com/zbmowrey/strata/engine/internal/harness/claudecode"
	"github.com/zbmowrey/strata/engine/internal/setup"
)

// TestClaudeCommandLineIsUnchanged holds the arguments to what the bench gave
// `claude` before the harness port existed (recorded at commit 43721f8).
func TestClaudeCommandLineIsUnchanged(t *testing.T) {
	t.Parallel()
	const tools = "Read,Write,Edit,MultiEdit,Glob,Grep,Agent,Skill,Bash(strata:*),Bash(git:*),Bash(ls:*),Bash(cat:*),Bash(go:*),Bash(uv:*),Bash(python3:*),Bash(pytest:*),Bash(grep:*),Bash(find:*),mcp__strata__strata_search,mcp__strata__strata_show"
	cases := []struct {
		name   string
		plugin string
		model  string
		sc     Scenario
		want   []string
	}{
		{
			name: "defaults", sc: Scenario{Prompt: "p q"},
			want: []string{
				"-p", "p q", "--output-format", "stream-json", "--verbose", "--permission-mode", "acceptEdits",
				"--allowedTools", tools, "--max-turns", "30",
			},
		},
		{
			name: "plugin, model and turns", plugin: "/plug", model: "opus",
			sc: Scenario{Prompt: "p q", Budget: Budget{MaxTurns: 7}},
			want: []string{
				"-p", "p q", "--output-format", "stream-json", "--verbose", "--permission-mode", "acceptEdits",
				"--allowedTools", tools, "--max-turns", "7", "--plugin-dir", "/plug", "--model", "opus",
			},
		},
		{
			name: "the scenario's own tools, in its order", model: "m",
			sc: Scenario{Prompt: "p q", AllowedTools: []string{"Bash(ls:*)", "Read"}},
			want: []string{
				"-p", "p q", "--output-format", "stream-json", "--verbose", "--permission-mode", "acceptEdits",
				"--allowedTools", "Bash(ls:*),Read", "--max-turns", "30", "--model", "m",
			},
		},
	}
	for _, c := range cases {
		got := claudecode.Runner{PluginDir: c.plugin}.Args(request(&c.sc, "/d", ProtocolOptions{Model: c.model}))
		if !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

// fakeAgent is a second harness.Runner: no program, no Claude Code format. Its
// instance has no hooks and its session is a list of calls.
type fakeAgent struct {
	seen  chan harness.Request
	calls []harness.Call
}

func (fakeAgent) Setup(ctx context.Context, dir string, opt setup.Options) error {
	opt.NoHooks = true
	_, err := setup.Init(ctx, dir, opt)
	return err
}

func (f fakeAgent) Run(_ context.Context, req harness.Request) (*harness.Trace, error) {
	f.seen <- req
	if _, err := os.Stat(filepath.Join(req.Dir, ".claude", "settings.json")); err == nil {
		return &harness.Trace{Result: "error_claude_wiring"}, nil
	}
	return &harness.Trace{
		Model: "fake-1", Result: "success", Calls: f.calls, CostUSD: 0.01, Turns: len(f.calls),
		Answer: "The session fixture has no teardown, so the pool stays open.",
	}, nil
}

func TestAnotherAgentRunsAScenario(t *testing.T) {
	t.Parallel()
	sc, err := Select(must(LoadSuite(SuiteStandard)), []string{"kb-first"})
	if err != nil {
		t.Fatal(err)
	}
	shell := func(line string) harness.Call {
		return harness.Call{Name: "Bash", Input: map[string]any{"command": line}}
	}
	search, read := shell("strata search tests hang at exit"), shell("cat tests/conftest.py")
	play := func(calls ...harness.Call) (RunResult, harness.Request) {
		agent := fakeAgent{calls: calls, seen: make(chan harness.Request, 1)}
		rep := RunProtocol(context.Background(), sc, ProtocolOptions{
			Runner: agent, Runs: 1, Model: "small",
			Gate: func(context.Context, string) (bool, string) { return true, "" },
		})
		return rep.Scenarios[0].Runs[0], <-agent.seen
	}
	got, req := play(search, shell("strata show pytest-fixture-teardown"), read)
	if !got.Pass || got.Model != "fake-1" || got.CostUSD != 0.01 || got.Turns != 3 {
		t.Fatalf("searched first: %+v", got)
	}
	if req.Prompt != sc[0].Prompt || req.Model != "small" || req.MaxTurns <= 0 || !req.Rights.Read || !req.Rights.Edit ||
		!slices.Contains(req.Rights.Run, "strata") || req.Dir == "" || len(req.Env) == 0 {
		t.Fatalf("request %+v", req)
	}
	got, _ = play(read, search)
	if got.Pass || !strings.Contains(strings.Join(got.Failures, "\n"), "came before") {
		t.Fatalf("read first: %+v", got)
	}
}
