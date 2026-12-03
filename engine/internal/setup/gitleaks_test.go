package setup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// legacyGitleaks is an instance's own config in the pre-8.25 form: a
// top-level [allowlist] table, which gitleaks refuses next to [[allowlists]].
const legacyGitleaks = `# gitleaks: default rules minus regenerable trees.
[extend]
useDefault = true

[allowlist]  # regenerable, gitignored
description = "regenerable, gitignored trees"
regexTarget = "line"
paths = [
  '''^\.venv/''',
  '''^data/lake/''',
]
regexes = ['''EXAMPLE''']
stopwords = ["sample"]
commits = ["deadbeef"]
`

// initInstance initializes an instance and opens it.
func initInstance(t *testing.T) (string, *config.Instance) {
	t.Helper()
	dir := gitRepo(t)
	if _, err := Init(context.Background(), dir, Options{Now: now}); err != nil {
		t.Fatal(err)
	}
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	return dir, inst
}

func upgrade(t *testing.T, inst *config.Instance) *Result {
	t.Helper()
	res, err := Upgrade(context.Background(), inst, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// gitleaksLoads checks that gitleaks accepts the config: with the pinned
// binary when it is on PATH, else structurally (it parses, and has no
// top-level [allowlist] next to [[allowlists]]).
func gitleaksLoads(t *testing.T, file string) {
	t.Helper()
	raw, err := os.ReadFile(file) //nolint:gosec // G304: test file
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := toml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("does not parse: %v\n%s", err, raw)
	}
	if _, legacy := doc["allowlist"]; legacy {
		t.Fatalf("[allowlist] left alongside [[allowlists]]:\n%s", raw)
	}
	bin, err := exec.LookPath("gitleaks")
	if err != nil {
		t.Log("gitleaks not on PATH: checked structure only")
		return
	}
	cmd := exec.CommandContext(context.Background(), bin, "dir", t.TempDir(), "--config", file, "--no-banner", "--exit-code", "0") //nolint:gosec // G204: the pinned scanner on a test config
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gitleaks refused the config: %v\n%s\n%s", err, out, raw)
	}
}

// Upgrade migrates a legacy [allowlist] to [[allowlists]] (keys, comments
// and the rest of the file unchanged) before adding the managed block, so
// gitleaks still loads the config; a second upgrade changes nothing.
func TestGitleaksLegacyAllowlistMigrated(t *testing.T) {
	t.Parallel()
	dir, inst := initInstance(t)
	testutil.WriteFile(t, dir, ".gitleaks.toml", legacyGitleaks)
	res := upgrade(t, inst)
	got := read(t, dir, ".gitleaks.toml")
	if !slices.Contains(res.Changed(), ".gitleaks.toml") || !strings.Contains(got, migrationNote+"\n[[allowlists]]  # regenerable, gitignored\n") ||
		!strings.Contains(got, "# >>> strata:derived") || !strings.HasPrefix(got, "# gitleaks: default rules minus regenerable trees.\n[extend]\n") {
		t.Fatalf("migrated .gitleaks.toml (changes %v):\n%s", res.Changes, got)
	}
	var doc struct {
		Allowlists []map[string]any `toml:"allowlists"`
	}
	if err := toml.Unmarshal([]byte(got), &doc); err != nil || len(doc.Allowlists) != 2 {
		t.Fatalf("migrated allowlists %v %+v", err, doc.Allowlists)
	}
	if paths, _ := doc.Allowlists[0]["paths"].([]any); doc.Allowlists[0]["regexTarget"] != "line" || len(paths) != 2 || doc.Allowlists[0]["commits"] == nil {
		t.Fatalf("migrated allowlist keys %+v", doc.Allowlists[0])
	}
	gitleaksLoads(t, filepath.Join(dir, ".gitleaks.toml"))
	if res := upgrade(t, inst); slices.Contains(res.Changed(), ".gitleaks.toml") || len(res.Warnings) != 0 {
		t.Fatalf("second upgrade rewrote a migrated file: %v %v", res.Changes, res.Warnings)
	}
	if again := read(t, dir, ".gitleaks.toml"); again != got {
		t.Fatalf("second upgrade changed the file:\n%s", again)
	}
}

// A legacy [allowlist] strata cannot migrate safely leaves the file
// untouched (no [[allowlists]] next to it) and is reported.
func TestGitleaksUnmigratableAllowlist(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"unknown key": "[allowlist]\npaths = ['''^x/''']\nfuture = true\n",
		"dotted keys": "allowlist.paths = ['''^x/''']\n",
		"inline":      "allowlist = { paths = ['''^x/'''] }\n",
		"bad toml":    "[allowlist\npaths = [\n",
		"subtable":    "[allowlist]\npaths = ['''^x/''']\n[allowlist.extra]\nk = 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, inst := initInstance(t)
			testutil.WriteFile(t, dir, ".gitleaks.toml", body)
			res := upgrade(t, inst)
			if got := read(t, dir, ".gitleaks.toml"); got != body {
				t.Fatalf("unmigratable file rewritten:\n%s", got)
			}
			if slices.Contains(res.Changed(), ".gitleaks.toml") || !slices.ContainsFunc(res.Warnings, func(w string) bool {
				return strings.Contains(w, ".gitleaks.toml") && strings.Contains(w, "[[allowlists]]")
			}) {
				t.Fatalf("not reported: %v %v", res.Changes, res.Warnings)
			}
		})
	}
}

// The managed block goes into the file a repo-scope gitleaks gate names
// with --config (resolved from its workdir); a config outside the
// repository is reported, not edited; a gate that only mentions gitleaks,
// or runs it per file, manages nothing.
func TestGitleaksGateDetection(t *testing.T) {
	t.Parallel()
	dir, inst := initInstance(t)
	if err := os.Remove(filepath.Join(dir, ".gitleaks.toml")); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "gl.toml")
	testutil.WriteFile(t, dir, "sec/gl.toml", legacyGitleaks)
	testutil.WriteFile(t, dir, ".strata/gates.toml", `
[[gate]]
id = "secrets"
desc = "gitleaks over the repository"
scope = "repo"
workdir = "./"
cmd = ["gitleaks", "dir", "{targets}", "--config", "sec/gl.toml"]

[[gate]]
id = "secrets-sub"
scope = "repo"
workdir = "sub"
cmd = ["/opt/bin/gitleaks", "dir", "{targets}", "--config=../sec/gl.toml"]

[[gate]]
id = "secrets-outside"
scope = "repo"
cmd = ["gitleaks", "dir", "{targets}", "-c", "`+outside+`"]

[[gate]]
id = "mentions"
desc = "not gitleaks"
scope = "repo"
cmd = ["echo", "gitleaks"]

[[gate]]
id = "per-file"
cmd = ["gitleaks", "dir", "{targets}"]
`)
	res := upgrade(t, inst)
	if got := read(t, dir, "sec/gl.toml"); !strings.Contains(got, "# >>> strata:derived") || strings.Count(got, "# >>> strata:derived") != 1 {
		t.Fatalf("--config file not managed (changes %v):\n%s", res.Changes, got)
	}
	gitleaksLoads(t, filepath.Join(dir, "sec", "gl.toml"))
	if exists(filepath.Join(dir, ".gitleaks.toml")) || exists(outside) {
		t.Fatalf("managed a config no gate reads: %v", res.Changes)
	}
	if !slices.ContainsFunc(res.Warnings, func(w string) bool { return strings.Contains(w, `"secrets-outside"`) && strings.Contains(w, outside) }) {
		t.Fatalf("outside config not reported: %v", res.Warnings)
	}
}

func TestConfigFlag(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		cmd  []string
		want string
		ok   bool
	}{
		{[]string{"gitleaks", "dir", "--config", "a.toml"}, "a.toml", true},
		{[]string{"gitleaks", "-c", "b.toml", "dir"}, "b.toml", true},
		{[]string{"gitleaks", "--config=c.toml"}, "c.toml", true},
		{[]string{"gitleaks", "dir", "--config"}, "", false},
		{[]string{"gitleaks", "dir", "."}, "", false},
	} {
		if got, ok := configFlag(c.cmd); got != c.want || ok != c.ok {
			t.Errorf("%v: %q %v", c.cmd, got, c.ok)
		}
	}
}
