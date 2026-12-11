package garden

import (
	"context"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// A shard's `gates:` entries resolve against the configured gate ids, not
// against documents; only an unknown gate is a broken link.
func TestGatesLinksResolveToGateIDs(t *testing.T) {
	t.Parallel()
	root := testutil.CopyFixture(t, "instance-basic")
	testutil.WriteFile(t, root, ".strata/gates.toml", `[[gate]]
id = "todo-wording"
desc = "probe"
applies_to = ["knowledge/**/*.md"]
stages = ["ci"]
cmd = ["true"]
parser = "lines"
lines_regex = '^(?P<file>\S+)$'
timeout = "5s"
`)
	testutil.WriteFile(t, root, "knowledge/practice/method/gated-rule.md", shard("gated-rule", "A rule enforced by a gate", "standard", "2026-06-01",
		"gates: [todo-wording, \"todo-wording/some-rule\", \"todo-wording:other\", no-such-gate]\n",
		"## Rule\nx\n## Rationale\ny\n## Enforcement\nGate todo-wording."))
	inst, err := config.Open(root, "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
	if err != nil {
		t.Fatal(err)
	}
	var broken []string
	for _, tk := range p.Tasks {
		if tk.Type == FixBrokenLink && tk.Targets[0] == "gated-rule" {
			target, _ := tk.Evidence["target"].(string)
			broken = append(broken, target)
		}
	}
	if len(broken) != 1 || broken[0] != "no-such-gate" {
		t.Errorf("broken gate links = %v, want [no-such-gate]", broken)
	}
}
