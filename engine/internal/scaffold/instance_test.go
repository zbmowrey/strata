package scaffold

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/pelletier/go-toml/v2"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestInstanceTemplates(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Paths.Knowledge = "kb"
	v := VarsFor(cfg, "1.2.3")
	for _, name := range []string{"config.toml", "synonyms.txt", "retrieval.yaml", "ci.yml", "claude-block.md"} {
		out, err := Render(name, v)
		if err != nil || out == "" {
			t.Fatalf("%s: %v", name, err)
		}
	}
	block, err := ClaudeBlock(v)
	if err != nil || !strings.Contains(block, "kb/") || strings.Contains(block, "{{") {
		t.Fatalf("claude block: %v\n%s", err, block)
	}
	if ci, _ := Render("ci.yml", v); !strings.Contains(ci, "@v1.2.3") {
		t.Fatalf("ci pin:\n%s", ci)
	}
	if _, err := Render("missing", v); err == nil {
		t.Fatal("missing template rendered")
	}
	if ig := LocalIgnores(cfg.Paths); !strings.Contains(ig, "/kb/_private/") || strings.Contains(ig, "perms.lock") {
		t.Fatalf("ignores:\n%s", ig)
	}
}

// The protocol block printed in docs/spec/08 §2 is the block `strata init`
// writes for a default instance, marker lines included (no drift).
func TestClaudeBlockMatchesSpec(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join(testutil.EngineDir(), "..", "docs", "spec", "08-claude-integration.md"))
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("docs/spec is not beside the engine module")
	}
	if err != nil {
		t.Fatal(err)
	}
	spec := string(raw)
	start := strings.Index(spec, "```markdown\n"+ClaudeMarkers.Begin+"\n")
	end := strings.Index(spec, ClaudeMarkers.End+"\n```")
	if start < 0 || end < start {
		t.Fatal("docs/spec/08 §2 has no fenced protocol block between the current markers")
	}
	got := spec[start+len("```markdown\n"+ClaudeMarkers.Begin+"\n") : end]
	want, err := ClaudeBlock(VarsFor(config.Default(), "0.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("docs/spec/08 §2 differs from templates/instance/claude-block.md.tmpl rendered for a default instance:\n%s", cmp.Diff(want, got))
	}
}

// The managed gitleaks allowlist parses as TOML and matches exactly
// strata's derived data, relative to the scan target.
func TestGitleaksAllowlist(t *testing.T) {
	t.Parallel()
	p := config.Default().Paths
	var doc struct {
		Allowlists []struct {
			Paths []string `toml:"paths"`
		} `toml:"allowlists"`
	}
	if err := toml.Unmarshal([]byte(GitleaksHeader+GitleaksAllowlist(p)), &doc); err != nil || len(doc.Allowlists) != 1 {
		t.Fatalf("%v %+v", err, doc)
	}
	var res []*regexp.Regexp
	for _, s := range doc.Allowlists[0].Paths {
		res = append(res, regexp.MustCompile(s))
	}
	for path, want := range map[string]bool{
		".strata/telemetry/2026-12.jsonl": true, "./.strata/cache/gates/x.json": true, ".strata/index.db-wal": true,
		".strata/index.lock": true, ".strata/session/a.json": true, ".strata/garden/l.jsonl": true, ".strata/bin/t": true,
		".strata/worktrees/w/a.txt": true, "scripts/.venv/lib/x.py": true, "scripts/a/b/target/x": true, "scripts/target/x": true,
		".env": false, "knowledge/_private/k.md": false, ".strata/config.toml": false, ".strata/index.lockx": false,
		".strata/cachex/y": false, "sub/.strata/cache/x": false, "target/x": false, ".strata/index.db/x": false,
	} {
		if got := slices.ContainsFunc(res, func(re *regexp.Regexp) bool { return re.MatchString(path) }); got != want {
			t.Errorf("%s: allowlisted=%v want %v", path, got, want)
		}
	}
	dirs, files := DerivedPaths(p)
	if slices.Contains(dirs, "knowledge/_private") || !slices.Contains(dirs, ".strata/cache") || !slices.Contains(files, ".strata/index.db*") {
		t.Fatalf("dirs=%v files=%v", dirs, files)
	}
}
