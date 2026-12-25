package scaffold_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/zbmowrey/strata/engine/internal/gates"
	"github.com/zbmowrey/strata/engine/internal/scaffold"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestDetectProfiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	testutil.WriteFile(t, dir, "engine/go.mod", "module x\n")
	testutil.WriteFile(t, dir, "web/app/tsconfig.json", "{}")
	testutil.WriteFile(t, dir, "scripts/run.sh", "echo\n")
	testutil.WriteFile(t, dir, "a/b/c/Cargo.toml", "") // too deep
	testutil.WriteFile(t, dir, "node_modules/x/pyproject.toml", "")
	testutil.WriteFile(t, dir, ".hidden/requirements.txt", "")
	got := scaffold.DetectProfiles(dir)
	if want := []string{"go", "ts", "shell", "docs", "security"}; !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if got := scaffold.DetectProfiles(t.TempDir()); !slices.Equal(got, []string{"docs", "security"}) {
		t.Fatalf("empty: %v", got)
	}
}

// Every profile template must parse as a valid gate set, and all of them
// together must not collide on gate ids.
func TestRenderGatesParses(t *testing.T) {
	t.Parallel()
	for _, p := range scaffold.Profiles {
		raw, err := scaffold.RenderGates([]string{p})
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := gates.Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v\n%s", p, err, raw)
		}
		if len(cfg.Gates) == 0 {
			t.Errorf("%s: no gates", p)
		}
	}
	raw, err := scaffold.RenderGates(scaffold.Profiles)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := gates.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"go-lint", "suppressions", "strata-lint", "secrets"} {
		if _, ok := cfg.Get(id); !ok {
			t.Errorf("missing gate %s", id)
		}
	}
	sast, ok := cfg.Get("sast")
	if !ok {
		t.Fatal("missing gate sast")
	}
	if i := slices.Index(sast.Cmd, "--jobs"); i < 0 || sast.Cmd[i+1] != "2" {
		t.Errorf("sast must bound semgrep's jobs, else it takes every core: %v", sast.Cmd)
	}
	if !strings.Contains(string(raw), "profiles: go, python") {
		t.Error("header lists profiles")
	}
	if _, err := scaffold.RenderGates([]string{"cobol"}); !errors.Is(err, scaffold.ErrUnknownProfile) {
		t.Fatalf("unknown profile: %v", err)
	}
}

func TestToolPins(t *testing.T) {
	t.Parallel()
	pins, err := scaffold.ToolPins([]string{"go"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := pins["golangci-lint"]; !ok || len(pins) == 0 {
		t.Fatalf("go pins %v", pins)
	}
	for name, p := range pins {
		if p.Profile != "go" || p.Version == "" || p.Install == "" || len(p.Check) == 0 {
			t.Errorf("%s: incomplete pin %+v", name, p)
		}
	}
	raw, err := scaffold.RenderTools(scaffold.Profiles)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Tools map[string]scaffold.ToolPin `toml:"tools"`
	}
	if err := toml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("tools.toml does not parse: %v\n%s", err, raw)
	}
	all, _ := scaffold.ToolPins(scaffold.Profiles)
	if len(doc.Tools) != len(all) {
		t.Fatalf("rendered %d tools, want %d", len(doc.Tools), len(all))
	}
	again, _ := scaffold.RenderTools(scaffold.Profiles)
	if !bytes.Equal(again, raw) {
		t.Fatal("RenderTools not deterministic")
	}
}

// osv-scanner v2 has no go.sum extractor (exit 128, "No package sources found"),
// so the deps gate must target go.mod or every Go repo fails deps/tool-failed.
func TestDepsGateTargetsGoMod(t *testing.T) {
	t.Parallel()
	raw, err := scaffold.RenderGates([]string{"security"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := gates.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	g, ok := cfg.Get("deps")
	if !ok {
		t.Fatal("no deps gate")
	}
	if !slices.Contains(g.AppliesTo, "**/go.mod") || slices.Contains(g.AppliesTo, "**/go.sum") {
		t.Fatalf("deps applies_to = %v, want **/go.mod and no **/go.sum", g.AppliesTo)
	}
}

// pip-audit must not build its own environment: with some uv-managed Pythons
// that aborts, and py-audit then fails in every new Python instance. The stubs
// stand in for uv and uvx; a failed export must fail the gate.
func TestPyAuditUsesResolvedPins(t *testing.T) {
	t.Parallel()
	raw, err := scaffold.RenderGates([]string{"python"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := gates.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	g, ok := cfg.Get("py-audit")
	if !ok {
		t.Fatal("no py-audit gate")
	}
	bin := t.TempDir()
	stub := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stub("uv", "[ -f broken ] && exit 2\necho \"$1==1.0\"\n")
	stub("uvx", "echo \"$@\"; cat\n")
	audit := func(files ...string) (string, error) {
		dir := t.TempDir()
		for _, f := range files {
			testutil.WriteFile(t, dir, f, "")
		}
		cmd := exec.CommandContext(t.Context(), g.Cmd[0], g.Cmd[1:]...)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.Output()
		return string(out), err
	}
	for _, flag := range []string{"--locked", "--no-hashes", "--all-packages"} { // stale lock fails; git dependencies pass; workspace members count
		if !strings.Contains(g.Cmd[2], flag) {
			t.Errorf("py-audit lacks %s: %v", flag, g.Cmd)
		}
	}
	const flags = "pip-audit -r /dev/stdin --no-deps --disable-pip\n"
	if out, err := audit("uv.lock"); err != nil || out != flags+"export==1.0\n" {
		t.Errorf("with a lockfile: %q %v", out, err)
	}
	if out, err := audit("pyproject.toml"); err != nil || out != flags+"pip==1.0\n" {
		t.Errorf("without a lockfile: %q %v", out, err)
	}
	if out, err := audit("uv.lock", "broken"); err == nil {
		t.Errorf("a failed export passed: %q", out)
	}
}

// Each script's tests run in their own process (all scripts are called main),
// the rest of the repository in one more; any failure fails the gate.
func TestPyTestRunsEachScriptAlone(t *testing.T) {
	t.Parallel()
	raw, err := scaffold.RenderGates([]string{"python"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := gates.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	g, ok := cfg.Get("py-test")
	if !ok {
		t.Fatal("no py-test gate")
	}
	bin := t.TempDir()
	// The stub logs its arguments and exits with the code in rc-<script>, or rc-rest.
	stub := "#!/bin/sh\nshift 3\necho \"$@\"\ncase \"$1\" in -o) f=${2##*/}; f=rc-${f%?} ;; *) f=rc-rest ;; esac\n[ ! -f \"$f\" ] || exit \"$(cat \"$f\")\"\n"
	if err := os.WriteFile(filepath.Join(bin, "uv"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	scripts := map[string]string{
		"scripts/x/one/script.yaml": "", "scripts/x/one/test_main.py": "", "scripts/x/two/script.yaml": "", "scripts/x/two/test_main.py": "",
		"scripts/x/gotool/script.yaml": "", "scripts/x/gotool/main_test.go": "",
	}
	const each, rest = "-o testpaths='scripts/x/one'\n-o testpaths='scripts/x/two'\n", "--ignore=scripts/x/one --ignore=scripts/x/two\n"
	for name, c := range map[string]struct {
		files, rc map[string]string
		out       string
		fails     bool
	}{
		"all pass":               {scripts, nil, each + rest, false},
		"one script fails":       {scripts, map[string]string{"rc-one": "1"}, each + rest, true},
		"the rest fails":         {scripts, map[string]string{"rc-rest": "1"}, each + rest, true},
		"the rest has no tests":  {scripts, map[string]string{"rc-rest": "5"}, each + rest, false},
		"one script is empty":    {scripts, map[string]string{"rc-one": "5"}, each + rest, false},
		"no tests anywhere":      {scripts, map[string]string{"rc-one": "5", "rc-two": "5", "rc-rest": "5"}, each + rest, true},
		"no scripts, no tests":   {nil, map[string]string{"rc-rest": "5"}, "\n", true},
		"no scripts, tests pass": {nil, nil, "\n", false},
	} {
		dir := t.TempDir()
		for _, files := range []map[string]string{c.files, c.rc} {
			for f, content := range files {
				testutil.WriteFile(t, dir, f, content)
			}
		}
		cmd := exec.CommandContext(t.Context(), g.Cmd[0], g.Cmd[1:]...)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.Output()
		if (err != nil) != c.fails || string(out) != c.out {
			t.Errorf("%s: %q %v", name, out, err)
		}
	}
}

// The scaffolded exec helper must carry a justified suppression, or a new
// instance's own SAST gate blocks the template on its first commit.
func TestExecTemplateSuppressesSAST(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("templates/scripts/lib/go/exec/exec.go.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command -- ")) {
		t.Fatal("exec template lacks a justified nosemgrep for dangerous-exec-command")
	}
}
