package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// departedInstance is a copy of instance-basic where three shards depart
// from rollback-procedure (lexical search only).
func departedInstance(t *testing.T) string {
	t.Helper()
	dir := testutil.CopyFixture(t, "instance-basic")
	for rel, block := range map[string]string{
		"infra/deploy/deploy-flow.md":                   "departs_from:\n  rollback-procedure: {reason: contract, what: no manual rollback window}\n",
		"database/migrations/migration-rollback.md":     "departs_from:\n  rollback-procedure: {reason: legacy, what: migrations roll back before the image}\n",
		"database/postgres/postgres-connection-pool.md": "departs_from:\n  rollback-procedure: {reason: contract, what: the pool is drained first}\n",
	} {
		p := filepath.Join(dir, "knowledge", filepath.FromSlash(rel))
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		stem := strings.TrimSuffix(filepath.Base(p), ".md")
		if err := os.WriteFile(p, []byte(strings.Replace(string(raw), "\nid: "+stem+"\n", "\nid: "+stem+"\n"+block, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := filepath.Join(dir, ".strata", "config.toml")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	extra := "\n[knowledge]\ndeparture_reasons = [\"contract\", \"legacy\"]\n[search]\ndense = \"off\"\n"
	if err := os.WriteFile(cfg, append(raw, []byte(extra)...), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestShowDepartures(t *testing.T) {
	t.Parallel()
	dir := departedInstance(t)
	out, errOut, code := run(t, "--root", dir, "show", "rollback-procedure")
	want := "\n## Departures (derived: shards that break this on purpose)\n" +
		"- deploy-flow (contract): no manual rollback window\n" +
		"- migration-rollback (legacy): migrations roll back before the image\n" +
		"- postgres-connection-pool (contract): the pool is drained first\n"
	if code != 0 || !strings.HasSuffix(out, want) {
		t.Fatalf("full: code=%d %s\n%s", code, errOut, out)
	}
	for _, mode := range []string{"--meta", "--brief"} {
		out, _, code := run(t, "--root", dir, "show", "rollback-procedure", mode)
		line := "departures: 3 (deploy-flow, migration-rollback, postgres-connection-pool)\n"
		if code != 0 || strings.Count(out, line) != 1 || strings.Contains(out, "## Departures") {
			t.Fatalf("%s: code=%d\n%s", mode, code, out)
		}
	}
	for _, args := range [][]string{{"show", "deploy-flow"}, {"show", "rollback-procedure", "--body"}} {
		if out, _, _ := run(t, append([]string{"--root", dir}, args...)...); strings.Contains(out, "Departures") || strings.Contains(out, "departures:") {
			t.Fatalf("%v adds nothing derived:\n%s", args, out)
		}
	}
	out, _, code = run(t, "--root", dir, "--format", "json", "show", "rollback-procedure")
	var res struct {
		Docs []struct {
			Content    string `json:"content"`
			Departures []struct {
				ID, Reason, What string
			} `json:"departures"`
		} `json:"docs"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || len(res.Docs) != 1 || len(res.Docs[0].Departures) != 3 ||
		res.Docs[0].Departures[1].ID != "migration-rollback" || res.Docs[0].Departures[1].Reason != "legacy" || strings.Contains(res.Docs[0].Content, "Departures") {
		t.Fatalf("json: code=%d %s", code, out)
	}
}

func TestSearchDepartedMarker(t *testing.T) {
	t.Parallel()
	dir := departedInstance(t)
	// The hit line is unchanged; the departing ids go on a continuation line
	// right under it, never truncated, even on a narrow terminal.
	out, _, code := run(t, "--root", dir, "search", "rollback procedure", "--limit", "3")
	lines := strings.Split(out, "\n")
	if code != 0 || len(lines) < 2 || !strings.HasPrefix(lines[0], "rollback-procedure ") || strings.Contains(lines[0], "departed") ||
		lines[1] != "  ↳ departed by: deploy-flow, migration-rollback +1" || strings.Count(out, "departed by") != 1 {
		t.Fatalf("line: code=%d\n%s", code, out)
	}
	out, _, _ = run(t, "--root", dir, "--format", "md", "search", "rollback procedure", "--limit", "1")
	if !strings.Contains(out, "Roll back a bad release") || !strings.Contains(out, "\n  ↳ departed by: deploy-flow, migration-rollback +1\n") {
		t.Fatalf("md: %s", out)
	}
	out, _, code = run(t, "--root", dir, "--format", "json", "search", "rollback procedure", "--limit", "3")
	var res struct {
		Results []struct {
			ID         string   `json:"id"`
			Departures []string `json:"departures"`
		} `json:"results"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil {
		t.Fatalf("json: code=%d %s", code, out)
	}
	for _, h := range res.Results {
		if (h.ID == "rollback-procedure") != (len(h.Departures) == 3) {
			t.Fatalf("json departures: %s", out)
		}
	}
	if out, _, code := run(t, "--root", dir, "lint"); code != 0 {
		t.Fatalf("lint: %d\n%s", code, out)
	}
}
