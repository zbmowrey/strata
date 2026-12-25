package setup

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/perms"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

var now = func() time.Time { return time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC) }

func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git", "hooks"), 0o750); err != nil {
		t.Fatal(err)
	}
	return dir
}

func actions(r *Result) map[string]string {
	m := map[string]string{}
	for _, c := range r.Changes {
		m[c.Path+"|"+c.Note] = c.Action
	}
	return m
}

func TestInitFreshDryRunWritesNothing(t *testing.T) {
	t.Parallel()
	dir := gitRepo(t)
	res, err := Init(context.Background(), dir, Options{Now: now, DryRun: true, Profiles: []string{"go"}, CI: true, Scripts: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".strata/config.toml", ".strata/gates.toml", "CLAUDE.md", ".github/workflows/strata.yml", ".git/hooks/pre-commit", "scripts/lib/"} {
		if !slices.Contains(res.Changed(), want) {
			t.Errorf("dry run missing %s: %v", want, res.Changed())
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 { // only .git
		t.Fatalf("dry run wrote files: %v", entries)
	}
}

func TestInitIdempotent(t *testing.T) {
	t.Parallel()
	dir := gitRepo(t)
	testutil.WriteFile(t, dir, "go.mod", "module example.com/x\n\ngo 1.26\n")
	testutil.WriteFile(t, dir, "CLAUDE.md", "# Mine\n\nkeep me\n")
	testutil.WriteFile(t, dir, ".gitignore", "node_modules\n/projects/\n")
	testutil.WriteFile(t, dir, ".claude/settings.json", `{"model":"x","permissions":{"allow":["Bash(make:*)"]}}`)
	res, err := Init(context.Background(), dir, Options{Now: now, Scripts: true, Version: "0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	if a := actions(res); a[".gitignore|replaced bare projects ignore with the managed projects block"] != Update {
		t.Errorf("legacy projects line not replaced: %v", a)
	}
	claude := read(t, dir, "CLAUDE.md")
	if !strings.HasPrefix(claude, "# Mine\n\nkeep me\n") || !strings.Contains(claude, "<!-- strata:begin v1") {
		t.Fatalf("CLAUDE.md:\n%s", claude)
	}
	gi := read(t, dir, ".gitignore")
	if strings.Contains(gi, "\n/projects/\n") || !strings.Contains(gi, "# >>> strata:projects") || !strings.Contains(gi, "/.strata/index.db*") {
		t.Fatalf(".gitignore:\n%s", gi)
	}
	if cfg := read(t, dir, ".strata/config.toml"); !strings.Contains(cfg, "[garden]\n") || !strings.Contains(cfg, `write_time_since = "2026-11-07"`) {
		t.Errorf("config.toml lacks the write-time cutover:\n%s", cfg)
	}
	settings := read(t, dir, ".claude/settings.json")
	for _, want := range []string{`"model": "x"`, "Bash(make:*)", "strata hook post-edit"} {
		if !strings.Contains(settings, want) {
			t.Errorf("settings missing %s:\n%s", want, settings)
		}
	}
	if !strings.Contains(read(t, dir, ".strata/gates.toml"), `id = "go-lint"`) || !exists(filepath.Join(dir, "scripts", "go.mod")) {
		t.Error("go profile not detected or scripts lib missing")
	}
	if fi, err := os.Stat(filepath.Join(dir, ".git", "hooks", "pre-commit")); err != nil || fi.Mode()&0o100 == 0 {
		t.Fatalf("pre-commit hook: %v", err)
	}
	again, err := Init(context.Background(), dir, Options{Now: now, Scripts: true, Version: "0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	var changed []string
	for _, c := range again.Changes {
		if c.Action != Skip && !strings.HasPrefix(c.Path, "knowledge/_hubs") && c.Path != "scripts/CATALOG.md" {
			changed = append(changed, c.Path+" "+c.Note)
		}
	}
	if len(changed) > 0 {
		t.Fatalf("second init changed: %v", changed)
	}
}

func TestInitForeignPreCommitAndNoHooks(t *testing.T) {
	t.Parallel()
	dir := gitRepo(t)
	testutil.WriteFile(t, dir, ".git/hooks/pre-commit", "#!/bin/sh\nmake lint\n")
	res, err := Init(context.Background(), dir, Options{Now: now, NoHooks: true})
	if err != nil {
		t.Fatal(err)
	}
	if a := actions(res); a[".git/hooks/pre-commit|a pre-commit hook exists; add `strata check --staged` to it"] != Skip {
		t.Fatalf("foreign hook: %v", a)
	}
	if exists(filepath.Join(dir, perms.SettingsFile)) {
		t.Fatal("--no-hooks wrote settings.json")
	}
}

// The opt-out is stored in config.toml, so later runs keep it; a config.toml
// that already exists is the user's and only gets a warning.
func TestNoHooksIsRemembered(t *testing.T) {
	t.Parallel()
	dir := gitRepo(t)
	if _, err := Init(context.Background(), dir, Options{Now: now, NoHooks: true}); err != nil {
		t.Fatal(err)
	}
	inst, err := config.Open(dir, "")
	if err != nil || inst.Config.Hooks.Wire || len(inst.Warnings) != 0 {
		t.Fatalf("choice not stored: %v %+v %v", err, inst.Config.Hooks, inst.Warnings)
	}
	if _, err := Upgrade(context.Background(), inst, Options{Now: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(context.Background(), dir, Options{Now: now}); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(dir, ".claude")) || exists(filepath.Join(dir, perms.LockFile)) {
		t.Fatal("upgrade or a second init wired an instance set up with --no-hooks")
	}
	inst.Config.Hooks.Wire = true // opting back in
	if _, err := Upgrade(context.Background(), inst, Options{Now: now}); err != nil || !exists(filepath.Join(dir, perms.SettingsFile)) {
		t.Fatalf("wire = true did not restore the wiring: %v", err)
	}

	wired := gitRepo(t)
	if _, err := Init(context.Background(), wired, Options{Now: now}); err != nil {
		t.Fatal(err)
	}
	cfg := read(t, wired, ConfigFile)
	res, err := Init(context.Background(), wired, Options{Now: now, NoHooks: true})
	if err != nil || !strings.Contains(strings.Join(res.Warnings, "\n"), "wire = false") {
		t.Fatalf("no warning for an existing config: %v %v", err, res.Warnings)
	}
	if read(t, wired, ConfigFile) != cfg {
		t.Fatal("user-owned config.toml edited")
	}
}

func TestInitNotGitAndBadProfile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	res, err := Init(context.Background(), dir, Options{Now: now, NoHooks: true})
	if err != nil || len(res.Warnings) == 0 {
		t.Fatalf("err %v warnings %v", err, res.Warnings)
	}
	if _, err := Init(context.Background(), t.TempDir(), Options{Now: now, Profiles: []string{"cobol"}}); err == nil {
		t.Fatal("unknown profile accepted")
	}
}

func TestUpgradeRefreshesBlock(t *testing.T) {
	t.Parallel()
	dir := gitRepo(t)
	if _, err := Init(context.Background(), dir, Options{Now: now}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "CLAUDE.md")
	raw := read(t, dir, "CLAUDE.md")
	if err := os.WriteFile(p, []byte(strings.Replace(raw, "Search before you act", "Search later", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := Upgrade(context.Background(), inst, Options{DryRun: true})
	if err != nil || !slices.Contains(res.Changed(), "CLAUDE.md") {
		t.Fatalf("dry upgrade: %v %v", err, res.Changed())
	}
	if _, err := Upgrade(context.Background(), inst, Options{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, dir, "CLAUDE.md"), "Search before you act") {
		t.Fatal("block not restored")
	}
	if res, err := InstallGitHook(context.Background(), inst, false); err != nil || len(res.Changed()) != 0 {
		t.Fatalf("hook reinstall: %v %v", err, res.Changed())
	}
}

func read(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// The security profile's sast gate passes .strata/semgrep/ to semgrep, which
// exits with a config error when the directory is missing: init creates the
// starter rules, and upgrade restores them.
func TestSemgrepRulesStarter(t *testing.T) {
	t.Parallel()
	dir := gitRepo(t)
	res, err := Init(context.Background(), dir, Options{Now: now, DryRun: true})
	if err != nil || !slices.Contains(res.Changed(), ".strata/semgrep/rules.yml") {
		t.Fatalf("dry init: %v %v", err, res.Changed())
	}
	if _, err := Init(context.Background(), dir, Options{Now: now}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, dir, ".strata/semgrep/rules.yml"), "rules: []") {
		t.Fatal("starter rules not written")
	}
	if err := os.RemoveAll(filepath.Join(dir, ".strata", "semgrep")); err != nil {
		t.Fatal(err)
	}
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Upgrade(context.Background(), inst, Options{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, dir, ".strata/semgrep/rules.yml"), "rules: []") {
		t.Fatal("upgrade did not restore the starter rules")
	}
	testutil.WriteFile(t, dir, ".strata/semgrep/mine.yml", "rules: []\n")
	if err := os.Remove(filepath.Join(dir, ".strata", "semgrep", "rules.yml")); err != nil {
		t.Fatal(err)
	}
	if res, err := Upgrade(context.Background(), inst, Options{}); err != nil || slices.Contains(res.Changed(), ".strata/semgrep/rules.yml") {
		t.Fatalf("an existing rules directory is the user's: %v %v", err, res.Changed())
	}
	other := gitRepo(t)
	testutil.WriteFile(t, other, ".strata/gates.toml", "")
	if res, err := Init(context.Background(), other, Options{Now: now}); err != nil || slices.Contains(res.Changed(), ".strata/semgrep/rules.yml") {
		t.Fatalf("no sast gate, no rules: %v %v", err, res.Changed())
	}
}

// Repo-scope cache keys skip strata's derived data, so the secrets gate's
// gitleaks must not read it: init writes the managed allowlist into a new
// .gitleaks.toml (extending the default rules), upgrade adds it to an
// existing one without touching the user's content, and an instance whose
// gates do not run gitleaks gets nothing.
func TestGitleaksDerivedAllowlist(t *testing.T) {
	t.Parallel()
	dir := gitRepo(t)
	if _, err := Init(context.Background(), dir, Options{Now: now}); err != nil {
		t.Fatal(err)
	}
	got := read(t, dir, ".gitleaks.toml")
	if !strings.HasPrefix(got, "[extend]\nuseDefault = true\n") || !strings.Contains(got, `'''^(?:\./)?\.strata/telemetry/'''`) {
		t.Fatalf("init .gitleaks.toml:\n%s", got)
	}
	if strings.Contains(got, "_private") || strings.Contains(got, ".env") {
		t.Fatalf("allowlist covers user files:\n%s", got)
	}
	user := "title = \"mine\"\n[extend]\nuseDefault = true\n"
	testutil.WriteFile(t, dir, ".gitleaks.toml", user)
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Upgrade(context.Background(), inst, Options{}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, ".gitleaks.toml"); !strings.HasPrefix(got, user) || !strings.Contains(got, "# >>> strata:derived") {
		t.Fatalf("upgrade .gitleaks.toml:\n%s", got)
	}
	if res, err := Upgrade(context.Background(), inst, Options{}); err != nil || slices.Contains(res.Changed(), ".gitleaks.toml") {
		t.Fatalf("second upgrade rewrote a current block: %v %v", err, res.Changed())
	}
	other := gitRepo(t)
	testutil.WriteFile(t, other, ".strata/gates.toml", "")
	if _, err := Init(context.Background(), other, Options{Now: now}); err != nil || exists(filepath.Join(other, ".gitleaks.toml")) {
		t.Fatalf("no gitleaks gate, no config: %v", err)
	}
}

// A fresh instance gets a _typos.toml that keeps stamped source hashes out of
// the typos gate while a real misspelling still fails; a repo with its own
// typos config keeps it alone (R-75).
func TestInitTyposConfigIgnoresSourceHashes(t *testing.T) {
	t.Parallel()
	dir := gitRepo(t)
	if _, err := Init(context.Background(), dir, Options{Now: now, Version: "0.1.0"}); err != nil {
		t.Fatal(err)
	}
	if cfg := read(t, dir, "_typos.toml"); !strings.Contains(cfg, "extend-ignore-re") {
		t.Fatalf("_typos.toml:\n%s", cfg)
	}
	own := gitRepo(t)
	testutil.WriteFile(t, own, "typos.toml", "[default]\n")
	if _, err := Init(context.Background(), own, Options{Now: now, Version: "0.1.0"}); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(own, "_typos.toml")) {
		t.Fatal("_typos.toml created beside the repo's own typos.toml")
	}
	if _, err := exec.LookPath("typos"); err != nil {
		t.Skip("typos not installed")
	}
	// 0xba and 0xdaa print as two short words typos corrects; both occur in
	// real xxh3 hashes. The misspelling is built so this file stays clean.
	lintMD := func(name, body string) ([]byte, error) {
		testutil.WriteFile(t, dir, name, body)
		return exec.CommandContext(t.Context(), "typos", "--force-exclude", "--format", "brief", filepath.Join(dir, name)).CombinedOutput()
	}
	sources := fmt.Sprintf("sources:\n  - { kind: file, ref: a.go, hash: \"xxh3:0123abcd4567ef89\" }\n"+
		"  - { kind: file, ref: b.go, hash: \"xxh3:91%x3c2d5e6f7a8b\" }\n  - { kind: file, ref: c.go, hash: \"xxh3:1%x2b3c4d5e6f70\" }\n", 0xba, 0xdaa)
	if out, err := lintMD("a.md", sources); err != nil {
		t.Fatalf("typos flagged source hashes: %v\n%s", err, out)
	}
	if out, err := lintMD("b.md", string([]byte{'t', 'e', 'h'})+" hash xxh3:0123abcd4567ef89\n"); err == nil {
		t.Fatalf("typos passed a real misspelling:\n%s", out)
	}
}
