package garden

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/telemetry"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestWindowsOutliveThirtyDayRetention: raw usage events are kept 30 days by
// default (owner decision 2026-12-10), yet the gardener's cold-shard window
// (180 days), its idle-script window (90 days) and its open flags (90 days)
// see as far as before, because pruned days stay as counts. Usage that only
// the aggregates remember keeps a shard from the archive and a deprecated
// script from removal; the aggregates hold event names, document ids and
// numbers and nothing else.
func TestWindowsOutliveThirtyDayRetention(t *testing.T) {
	t.Parallel()
	inst := seeded(t)
	if inst.Config.Telemetry.Retention != config.Days(30) || inst.Config.Knowledge.ColdAfter != config.Days(180) {
		t.Fatalf("defaults: retention %v, cold_after %v", inst.Config.Telemetry.Retention, inst.Config.Knowledge.ColdAfter)
	}
	root := inst.Root
	// Two shards as old and unlinked as k8s-old-ingress, and a second
	// deprecated script. One of each pair was last used 170 (shards) or 60
	// (script) days ago.
	for _, id := range []string{"k8s-shown-once", "k8s-listed-once"} {
		testutil.WriteFile(t, root, "knowledge/infra/k8s/"+id+".md", shard(id, "Old notes "+id, "reference", "2025-01-10", "", "Notes nobody links to: "+id+"."))
	}
	raw, err := os.ReadFile(inst.Path("scripts/infra/check-deploy-config/script.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, root, "scripts/infra/check-deploy-config/script.yaml", strings.Replace(string(raw), "status: active", "status: deprecated", 1))

	if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(telemetry.Dir))); err != nil {
		t.Fatal(err)
	}
	day := func(ago int) string { return today.AddDate(0, 0, -ago).Format(time.DateOnly) }
	daily := func(ago int, lines ...string) {
		testutil.WriteFile(t, root, telemetry.Dir+"/"+day(ago)+".jsonl", strings.Join(lines, "\n")+"\n")
	}
	daily(200, ev(day(200), "CANARY-session-0", "search", `"query":"CANARY oldest","filters":["tag:CANARY"],"zero":false,"top_ids":["postgres-connection-pool"]`))
	daily(170,
		ev(day(170), "CANARY-session-1", "show", `"ids":["k8s-shown-once#notes"]`),
		ev(day(170), "CANARY-session-1", "search", `"query":"CANARY ingress","filters":["tag:CANARY"],"zero":false,"top_ids":["k8s-listed-once"]`))
	daily(60,
		ev(day(60), "CANARY-session-2", "script_run", `"id":"check-deploy-config","exit":0,"ms":12`),
		ev(day(60), "CANARY-session-2", "flag", `"id":"jwt-clock-skew","kind":"unclear","why":"flagged 60 days ago"`))
	daily(5, ev(day(5), "CANARY-session-3", "search", `"query":"CANARY recent","zero":false,"top_ids":["auth-token-storage"]`))

	rep, err := telemetry.Prune(inst, today, false)
	if err != nil || rep.Events != 4 || len(rep.Days) != 3 {
		t.Fatalf("prune: %v %+v", err, rep)
	}
	left, err := telemetry.Read(inst, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range left {
		if e.Time.Before(today.AddDate(0, 0, -31)) && e.Name != "flag" {
			t.Fatalf("a raw %s event from %s outlived the 30 days", e.Name, e.Time.Format(time.DateOnly))
		}
	}
	if len(left) != 2 {
		t.Fatalf("raw events left: %+v", left)
	}

	tasks := func() map[string][]string {
		t.Helper()
		p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string][]string{}
		for _, task := range p.Tasks {
			out[task.Type] = append(out[task.Type], task.Targets...)
		}
		return out
	}
	got := tasks()
	// Cold: the shard nobody used in 180 days is a candidate; the two the
	// aggregates remember (one shown, one only listed by a search) are not.
	if cold := got[ArchiveCold]; !slices.Contains(cold, "k8s-old-ingress") || slices.Contains(cold, "k8s-shown-once") || slices.Contains(cold, "k8s-listed-once") {
		t.Errorf("archive-cold targets: %v", cold)
	}
	// Idle: the deprecated script nobody ran in 90 days goes; the one run 60
	// days ago stays.
	if idle := got[DeprecatedScript]; fmt.Sprint(idle) != "[check-migrations]" {
		t.Errorf("deprecated-script-removal targets: %v", idle)
	}
	// The 60-day-old flag is still open.
	if flagged := got[ReviewFlag]; fmt.Sprint(flagged) != "[jwt-clock-skew]" {
		t.Errorf("review-flag targets: %v", flagged)
	}

	// The aggregates: event names, document ids, numbers. Nothing else.
	docs := map[string]bool{"postgres-connection-pool": true, "k8s-shown-once": true, "k8s-listed-once": true, "check-deploy-config": true}
	numbers := []string{"total", "sessions", "searches", "zero_results", "shows", "shows_joined"}
	files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(telemetry.RollupDir), "*.json"))
	if err != nil || len(files) != 3 {
		t.Fatalf("aggregate files: %v %v", err, files)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f) //nolint:gosec // G304: test fixture
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"CANARY", "query", "filters", "session-", "why", "flagged", "jwt-clock-skew"} {
			if strings.Contains(string(raw), banned) {
				t.Errorf("%s holds %q", filepath.Base(f), banned)
			}
		}
		var ro struct {
			Days map[string]map[string]json.RawMessage `json:"days"`
		}
		if err := json.Unmarshal(raw, &ro); err != nil {
			t.Fatal(err)
		}
		for d, fields := range ro.Days {
			for key, val := range fields {
				counts := map[string]int{}
				var n int
				switch {
				case slices.Contains(numbers, key):
					if json.Unmarshal(val, &n) != nil {
						t.Errorf("%s %s: not a number: %s", d, key, val)
					}
				case key == "events" || key == "shown" || key == "surfaced" || key == "ran":
					if json.Unmarshal(val, &counts) != nil {
						t.Errorf("%s %s: not a map of counts: %s", d, key, val)
					}
				default:
					t.Errorf("%s: unexpected field %q", d, key)
				}
				for id := range counts {
					if known := docs[id]; key != "events" && !known {
						t.Errorf("%s %s: %q is not a document id", d, key, id)
					}
					if key == "events" && !slices.Contains([]string{"search", "show", "script_run", "flag"}, id) {
						t.Errorf("%s events: %q is not an event name", d, id)
					}
				}
			}
		}
	}

	// Control: without the aggregates 30 days of raw events do not reach the
	// windows, so neither analysis proposes anything (a young log must not
	// make every old shard look cold); the flag, kept raw, is still there.
	if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(telemetry.RollupDir))); err != nil {
		t.Fatal(err)
	}
	got = tasks()
	if len(got[ArchiveCold])+len(got[DeprecatedScript]) != 0 || fmt.Sprint(got[ReviewFlag]) != "[jwt-clock-skew]" {
		t.Errorf("without aggregates: cold %v, idle %v, flags %v", got[ArchiveCold], got[DeprecatedScript], got[ReviewFlag])
	}
}
