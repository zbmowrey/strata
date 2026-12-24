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
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o700); err != nil { //nolint:gosec // G306: an executable test double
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
		cmd := exec.CommandContext(t.Context(), g.Cmd[0], g.Cmd[1:]...) //nolint:gosec // G204: the template's own command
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
