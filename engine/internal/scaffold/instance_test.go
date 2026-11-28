package scaffold

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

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
