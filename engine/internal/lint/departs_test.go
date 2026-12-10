package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/schema"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestDepartsUnknownTarget(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	p := filepath.Join(dir, "knowledge", "infra", "deploy", "deploy-flow.md")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	block := "departs_from:\n  rollback-procedure: {reason: contract, what: no manual approval step}\n  no-such-shard: {reason: contract, what: x}\n  pg-pool: {reason: contract, what: y}\n"
	out := strings.Replace(string(raw), "\nid: deploy-flow\n", "\nid: deploy-flow\n"+block, 1)
	if out == string(raw) {
		t.Fatal("fixture: no id line")
	}
	if err := os.WriteFile(p, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := Run(open(t, dir), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []finding.Finding
	for _, f := range rep.Findings {
		if f.Rule == schema.RuleDepartsTarget {
			got = append(got, f)
		}
	}
	if len(got) != 2 || got[0].Severity != finding.Error || got[0].File != "knowledge/infra/deploy/deploy-flow.md" {
		t.Fatalf("findings: %+v (all: %+v)", got, rep.Findings)
	}
	msgs := got[0].Message + " | " + got[1].Message + " | " + got[0].FixHint + " | " + got[1].FixHint
	if !strings.Contains(msgs, `"no-such-shard"`) || !strings.Contains(msgs, "use the id postgres-connection-pool, not an alias") {
		t.Fatalf("messages: %s", msgs)
	}
	if len(rep.Findings) != 2 {
		t.Fatalf("other findings: %+v", rep.Findings)
	}
}
