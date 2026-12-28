package gates

import (
	"bytes"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const slowFile = "a.txt"

func slowGates(t *testing.T, extra string) *Runner {
	t.Helper()
	inst, _ := repo(t, map[string]string{slowFile: "x\n"})
	slow := tool(t, "slow", "exec sleep 30")
	return &Runner{Inst: inst, Cfg: cfgOf(t, `
[[gate]]
id = "other"
cmd = ["`+slow+`", "{targets}"]
timeout = "1s"
[[gate]]
id = "secrets"
cmd = ["`+slow+`", "--redact", "{targets}"]
timeout = "1s"
`+extra)}
}

func gateNamed(t *testing.T, rep *Report, id string) GateResult {
	t.Helper()
	i := slices.IndexFunc(rep.Gates, func(g GateResult) bool { return g.ID == id })
	if i < 0 {
		t.Fatalf("no result for gate %s", id)
	}
	return rep.Gates[i]
}

// Only the gate that asks for it blocks on a timeout, at every stage; without
// the setting nothing changes.
func TestTimeoutBlocksOnlyWhereSet(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		extra string
		want  []string
	}{
		"set":     {"timeout_blocks = true\n", []string{"secrets"}},
		"off":     {"timeout_blocks = false\n", nil},
		"not set": {"", nil},
	} {
		for stage, rerun := range map[string]string{
			StageStop:   "`strata check --changed --gate secrets`",
			StageCommit: "`strata check --staged --gate secrets`",
			StageCI:     "`strata check --all --gate secrets`",
		} {
			t.Run(name+" "+stage, func(t *testing.T) {
				t.Parallel()
				r := slowGates(t, tc.extra)
				rep, err := r.Run(t.Context(), Request{Stage: stage, Files: []string{slowFile}})
				if err != nil {
					t.Fatal(err)
				}
				if got := ids(rep.Blocking); !slices.Equal(got, tc.want) {
					t.Fatalf("blocking gates = %v, want %v", got, tc.want)
				}
				if got := gateNamed(t, rep, "secrets"); got.Status != StatusTimeout || got.Blocking != len(tc.want) {
					t.Errorf("status %s with %d blocking", got.Status, got.Blocking)
				}
				for _, f := range rep.Advisory {
					if f.Message != "gate timed out after 1s" || f.FixHint != "" || f.Severity != "warning" {
						t.Errorf("a gate without the setting changed: %+v", f)
					}
				}
				if len(tc.want) == 0 {
					return
				}
				out := Format(rep)
				for _, want := range []string{"timed out after 1s", "did not finish", rerun, "--redact a.txt`"} {
					if !strings.Contains(out, want) {
						t.Errorf("the report lacks %q:\n%s", want, out)
					}
				}
			})
		}
	}
}

// Claude Code kills the Stop hook after a while, and a killed hook reports
// nothing. The gate must end, and block, before that.
func TestTimeoutBlocksBeforeTheHookIsKilled(t *testing.T) {
	t.Parallel()
	r := slowGates(t, "timeout_blocks = true\n")
	for i := range r.Cfg.Gates {
		r.Cfg.Gates[i].Timeout = "4s"
	}
	rep, err := r.Run(t.Context(), Request{Stage: StageStop, Files: []string{slowFile}, HookLimit: time.Now().Add(500 * time.Millisecond)})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(rep.Blocking); !slices.Equal(got, []string{"secrets"}) {
		t.Fatalf("blocking gates = %v", got)
	}
	if ms := gateNamed(t, rep, "secrets").MS; ms >= 4000 {
		t.Errorf("ran %d ms, past the deadline", ms)
	}
	if ms := gateNamed(t, rep, "other").MS; ms < 4000 {
		t.Errorf("a gate without the setting was cut to %d ms", ms)
	}
}

func TestBaselinedScanNote(t *testing.T) {
	t.Parallel()
	r := slowGates(t, `baseline = "baseline.json"
parser = "gitleaks-json"
`)
	if n, err := AcceptBaseline(t.Context(), r.Inst, r.Cfg, "secrets", true); err != nil || n != 1 {
		t.Fatalf("baseline: %d %v", n, err)
	}
	r.Cfg.Gates[0].TimeoutBlocks = true
	rep, err := r.Run(t.Context(), Request{Stage: StageStop, Files: []string{slowFile}})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Baselined != 1 || !strings.Contains(Format(rep), "secrets: the secret scan stopped") {
		t.Errorf("missing baselined scan note: %s", Format(rep))
	}
}

// A baseline entry never stands for a check that did not finish.
func TestTimeoutIsNeverBaselined(t *testing.T) {
	t.Parallel()
	r := slowGates(t, "baseline = \"baseline.json\"\n")
	accept := func() (int, error) { return AcceptBaseline(t.Context(), r.Inst, r.Cfg, "secrets", true) }
	if n, err := accept(); err != nil || n != 1 {
		t.Fatalf("without the setting: %d, %v", n, err)
	}
	r.Cfg.Gates[1].TimeoutBlocks = true
	before, err := os.ReadFile(r.Inst.Path("baseline.json"))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := r.Run(t.Context(), Request{Stage: StageCI, Files: []string{slowFile}})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(rep.Blocking); !slices.Equal(got, []string{"secrets"}) {
		t.Errorf("blocking gates = %v", got)
	}
	if _, err := accept(); err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Errorf("recorded an unfinished check: %v", err)
	}
	if after, err := os.ReadFile(r.Inst.Path("baseline.json")); err != nil || !bytes.Equal(after, before) {
		t.Errorf("the baseline changed: %v\n%s", err, after)
	}
}

// The real shape of the secrets gate: the tree scan or the scan of the staged
// content runs out of time at commit.
func TestSecretsScanTimeoutBlocksCommit(t *testing.T) {
	t.Parallel()
	for name, slowIn := range map[string]string{"tree": "[ -d .git ]", "staged content": "[ ! -d .git ]"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inst, dir := secretsRepo(t, map[string]string{noteFile: "x"})
			bin := tool(t, gitleaksTool, "[ \"$1\" = version ] && { echo v1; exit; }\n"+slowIn+" && exec sleep 30\necho '[]'")
			testutil.WriteFile(t, dir, noteFile, "staged")
			sh(t, dir, "git", "add", noteFile)
			testutil.WriteFile(t, dir, noteFile, "later")
			r := secretsRunner(inst, bin)
			g := &r.Cfg.Gates[0]
			g.Timeout = "1s"
			// An advisory gate adds nothing to the blocking list, so its cut scan is not said there.
			advisory, no := *g, false
			advisory.Blocking = &no
			if cut := []finding.Finding{{Rule: ruleTimeout}}; !g.cutShort(cut) || advisory.cutShort(cut) {
				t.Errorf("cutShort: want true for a blocking gate and false for an advisory one")
			}
			for _, blocks := range []bool{false, true} {
				g.TimeoutBlocks = blocks
				rep, err := r.Run(t.Context(), Request{Stage: StageCommit, Files: []string{noteFile}})
				if err != nil {
					t.Fatal(err)
				}
				if rep.Gates[0].Status != StatusTimeout || rep.Blocked() != blocks {
					t.Errorf("timeout_blocks=%v: status %s, blocked %v", blocks, rep.Gates[0].Status, rep.Blocked())
				}
				// The finding that blocks already says what was not checked.
				if strings.Contains(Format(rep), "may be incomplete") {
					t.Errorf("timeout_blocks=%v: said twice:\n%s", blocks, Format(rep))
				}
			}
		})
	}
}

func TestTimeoutBlocksNeedsABlockingTool(t *testing.T) {
	t.Parallel()
	for _, gate := range []string{"cmd = [\"x\"]\nblocking = false", "builtin = \"suppressions\""} {
		if _, err := Parse([]byte("[[gate]]\nid = \"g\"\ntimeout_blocks = true\n" + gate + "\n")); err == nil || !strings.Contains(err.Error(), "timeout_blocks") {
			t.Errorf("%s: accepted (%v)", gate, err)
		}
	}
}

func TestTimeoutBlocksSwitchedOff(t *testing.T) {
	t.Parallel()
	on := cfgOf(t, "[[gate]]\nid = \"g\"\ncmd = [\"x\"]\ntimeout_blocks = true\n")
	off := cfgOf(t, "[[gate]]\nid = \"g\"\ncmd = [\"x\"]\n")
	if got := SwitchedOff(on, off); len(got) != 1 || !strings.Contains(got[0], "timeout") {
		t.Errorf("not noticed: %v", got)
	}
	if got := SwitchedOff(off, on); len(got) != 0 {
		t.Errorf("a stricter gate reads as switched off: %v", got)
	}
}

// The command must do what it says when pasted: names are filled in and quoted,
// and a list that is not spelled out leaves a command that no shell runs.
func TestTimeoutHintCommand(t *testing.T) {
	t.Parallel()
	many := make([]string, 200)
	for i := range many {
		many[i] = "some/file.txt"
	}
	for name, tc := range map[string]struct {
		gate  Gate
		files []string
		want  string
	}{
		"files":         {Gate{Cmd: []string{"scan", "{targets}"}}, []string{"a b.txt", "it's $(x).md"}, "`scan 'a b.txt' 'it'\\''s $(x).md'`"},
		"arguments":     {Gate{Cmd: []string{"bash", "-c", "sleep 30; echo $1", "{targets}"}}, []string{"a"}, "`bash -c 'sleep 30; echo $1' a`"},
		"too many":      {Gate{Cmd: []string{"scan", "{targets}"}}, many, "`scan (<the files to check>)`"},
		"line break":    {Gate{Cmd: []string{"scan", "{targets}"}}, []string{"a\nb"}, "`scan (<the files to check>)`"},
		"hidden":        {Gate{Cmd: []string{"scan", "{targets}"}}, []string{"a\xe2\x80\xaeb"}, "`scan (<the files to check>)`"},
		"not UTF-8":     {Gate{Cmd: []string{"scan", "{targets}"}}, []string{"a\x9bb"}, "`scan (<the files to check>)`"},
		"zsh":           {Gate{Cmd: []string{"scan", "{targets}"}}, []string{"=ls"}, "`scan '=ls'`"},
		"module":        {Gate{Cmd: []string{"scan", "{targets}"}, Module: "go.mod"}, []string{"m/a.go"}, "`scan (<the files to check>)` in each folder with a go.mod"},
		"staged source": {Gate{Cmd: []string{"gitleaks", "dir", "{targets}"}, Scope: ScopeRepo, RepoTarget: ".", Parser: ParserGitleaks}, nil, "`gitleaks dir .` in the repository's top folder, which reads the working tree and not what is staged"},
	} {
		if got := tc.gate.timeoutHint(Request{Stage: StageCommit}, tc.files); !strings.Contains(got, tc.want) {
			t.Errorf("%s: %s\nwant %s", name, got, tc.want)
		}
	}
	for _, rest := range []string{"", " --redact"} {
		if err := exec.CommandContext(t.Context(), "sh", "-n", "-c", "scan (<the files to check>)"+rest).Run(); err == nil {
			t.Errorf("a shell accepts the placeholder before %q", rest)
		}
	}
}

func TestTimeoutHintNamesTheWorkdir(t *testing.T) {
	t.Parallel()
	g := Gate{ID: "g", Scope: ScopeRepo, RepoTarget: ".", Workdir: "sub", Cmd: []string{"scan", "{targets}"}}
	if got := g.timeoutHint(Request{Stage: StageEdit}, nil); !strings.Contains(got, "`scan .` in sub") || !strings.Contains(got, "--stage edit") {
		t.Error(got)
	}
}
