package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestSourcesStampAndDriftMarkers drives the loop through the CLI: stamp,
// change the cited file, see the marker in search (line and json) and
// show, re-stamp, marker gone.
func TestSourcesStampAndDriftMarkers(t *testing.T) { //nolint:paralleltest // sets STRATA_NOW
	t.Setenv(NowEnv, "2026-11-07T12:00:00Z")
	dir := testutil.CopyFixture(t, "instance-basic")
	testutil.WriteFile(t, dir, "notes/a.yaml", "replicas: 2\n")
	rel := "knowledge/infra/drift/zebra-cli.md"
	testutil.WriteFile(t, dir, rel, "---\nid: zebra-cli\ntitle: Zebrafish replicas\nsummary: Zebrafish runs two replicas.\ntype: fact\ntags: [garden]\nstatus: active\ntrust: observed\ncreated: 2026-10-01\nupdated: 2026-10-01\nsources:\n"+
		"  - { kind: file, ref: \"notes/a.yaml (replicas)\", at: 2026-10-01 }\n  - { kind: file, ref: notes/gone.yaml, at: 2026-10-01 }\n  - { kind: session, ref: s-1 }\n---\nZebrafish body.\n")

	out, _, code := run(t, "--root", dir, "sources", "stamp", "zebra-cli")
	want := rel + "\nskipped (missing) zebra-cli: notes/gone.yaml\nstamped 1 source in 1 shard · 2 skipped (missing 1, not-file 1)\n"
	if code != 0 || out != want {
		t.Fatalf("stamp: %d %q", code, out)
	}
	out, _, code = run(t, "--root", dir, "--format", "json", "sources", "stamp", "zebra-cli")
	var res struct {
		Skipped   map[string]int `json:"skipped"`
		Written   []string       `json:"written"`
		Stamped   int            `json:"stamped"`
		Unchanged int            `json:"unchanged"`
		V         int            `json:"v"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != 0 || res.V != 1 || res.Unchanged != 1 || res.Stamped != 0 || res.Written == nil || res.Skipped["missing"] != 1 {
		t.Fatalf("stamp json: %d %v %q", code, err, out)
	}
	// --source: one source by its ref; an unknown ref is a usage error.
	if out, _, code = run(t, "--root", dir, "sources", "stamp", "zebra-cli", "--source", "notes/a.yaml (replicas)"); code != 0 || out != "stamped 0 sources in 0 shards · 1 unchanged\n" {
		t.Fatalf("stamp --source: %d %q", code, out)
	}
	if _, _, code = run(t, "--root", dir, "sources", "stamp", "zebra-cli", "--source", "notes/a.yaml"); code != fail.Usage {
		t.Fatalf("stamp --source with an unknown ref: %d", code)
	}
	if _, _, code = run(t, "--root", dir, "sources", "stamp"); code != fail.Usage {
		t.Fatalf("no ids: %d", code)
	}
	if out, _, code = run(t, "--root", dir, "lint", rel); code != 0 {
		t.Fatalf("a stamped shard should lint clean: %d %s", code, out)
	}

	if out, _, _ = run(t, "--root", dir, "search", "zebrafish"); strings.Contains(out, "drifted") {
		t.Fatalf("unchanged file marked: %q", out)
	}
	testutil.WriteFile(t, dir, "notes/a.yaml", "replicas: 30\n")
	out, _, code = run(t, "--root", dir, "search", "zebrafish")
	if code != 0 || !strings.Contains(out, "(drifted) Zebrafish replicas") || !strings.Contains(out, "1 drifted (a cited file changed") {
		t.Fatalf("search line: %d %q", code, out)
	}
	out, _, _ = run(t, "--root", dir, "--format", "json", "search", "zebrafish")
	if !strings.Contains(out, `"drifted":true`) || !strings.Contains(out, `"drifted_sources":["notes/a.yaml (replicas)"]`) {
		t.Fatalf("search json: %q", out)
	}
	out, _, _ = run(t, "--root", dir, "show", "zebra-cli")
	if !strings.Contains(out, "\n⚠ drifted: notes/a.yaml (replicas) changed since") || !strings.Contains(out, "strata sources stamp zebra-cli") {
		t.Fatalf("show: %q", out)
	}

	if _, _, code = run(t, "--root", dir, "sources", "stamp", "--all", "--missing-only"); code != 0 {
		t.Fatalf("stamp --all: %d", code)
	}
	if out, _, _ = run(t, "--root", dir, "search", "zebrafish"); !strings.Contains(out, "(drifted)") {
		t.Fatalf("--missing-only must leave a drifted hash alone: %q", out)
	}
	if _, _, code = run(t, "--root", dir, "sources", "stamp", "zebra-cli"); code != 0 {
		t.Fatalf("re-stamp: %d", code)
	}
	if out, _, _ = run(t, "--root", dir, "search", "zebrafish"); strings.Contains(out, "drifted") {
		t.Fatalf("re-stamped shard still marked: %q", out)
	}
}
