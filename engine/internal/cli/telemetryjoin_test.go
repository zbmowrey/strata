package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

var qidFooter = regexp.MustCompile(`(?m)(^| · )q:([a-z2-7]{5})$`)

// telemetryEvents reads the day's events of an instance (TestMain pins the day).
func telemetryEvents(t *testing.T, dir string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ".strata", "telemetry", "2026-11-07.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

// A search prints its query id; a show of a listed id is joined to that
// search with its rank, with nothing passed by the caller.
func TestSearchShowJoin(t *testing.T) {
	t.Setenv("STRATA_SESSION", "join-session")
	t.Setenv("CLAUDE_SESSION_ID", "")
	dir := testutil.CopyFixture(t, "instance-basic")
	first, _, code := run(t, "--root", dir, "search", "fixture teardown", "--limit", "8")
	m := qidFooter.FindStringSubmatch(first)
	if code != 0 || m == nil {
		t.Fatalf("no query id on the listing (%d):\n%s", code, first)
	}
	q1 := m[2]
	if added := len(m[0]); added > 12 {
		t.Fatalf("the query id adds %d characters to a listing", added)
	}
	second, _, _ := run(t, "--root", dir, "search", "rollback")
	q2 := qidFooter.FindStringSubmatch(second)[2]
	if q1 == q2 {
		t.Fatal("two searches share a query id")
	}
	js, _, _ := run(t, "--root", dir, "--format", "json", "search", "coverage")
	var res struct {
		QID     string `json:"qid"`
		Results []struct {
			ID string `json:"id"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(js), &res); err != nil || len(res.QID) != 5 {
		t.Fatalf("json qid: %v %q", err, res.QID)
	}
	// The show follows two later searches and is still joined to the first.
	ids := regexp.MustCompile(`(?m)^(\S+) {2}`).FindAllStringSubmatch(first, -1)
	if len(ids) < 7 {
		t.Fatalf("want at least 7 hits:\n%s", first)
	}
	seventh := ids[6][1]
	if _, _, code := run(t, "--root", dir, "show", seventh, "--brief"); code != 0 {
		t.Fatalf("show: %d", code)
	}
	if _, _, code := run(t, "--root", dir, "show", "--q", "q:"+q2, ids[0][1], "--brief"); code != 0 {
		t.Fatalf("show --q: %d", code)
	}
	t.Setenv(QIDEnv, res.QID)
	if _, _, code := run(t, "--root", dir, "show", res.Results[0].ID, "--brief"); code != 0 {
		t.Fatalf("show with %s: %d", QIDEnv, code)
	}
	t.Setenv(QIDEnv, "")
	evs := telemetryEvents(t, dir)
	var searches, shows []map[string]any
	for _, e := range evs {
		switch e["event"] {
		case "search":
			searches = append(searches, e)
		case "show":
			shows = append(shows, e)
		}
	}
	top, _ := searches[0]["top_ids"].([]any)
	more, _ := searches[0]["more_ids"].([]any)
	if len(searches) != 3 || len(shows) != 3 || searches[0]["qid"] != q1 || len(top) != 5 || len(more) != 3 {
		t.Fatalf("events: %v", evs)
	}
	from := func(e map[string]any) map[string]any {
		list, _ := e["from"].([]any)
		if len(list) != 1 {
			t.Fatalf("from: %v", e)
		}
		f, _ := list[0].(map[string]any)
		return f
	}
	if f := from(shows[0]); f["qid"] != q1 || f["rank"] != float64(7) || f["how"] != "session" || f["id"] != seventh {
		t.Fatalf("session join: %v", f)
	}
	if f := from(shows[1]); f["qid"] != q2 || f["how"] != "flag" {
		t.Fatalf("flag join: %v", f)
	}
	if f := from(shows[2]); f["qid"] != res.QID || f["how"] != "env" || f["rank"] != float64(1) {
		t.Fatalf("env join: %v", f)
	}

	trail, _, code := run(t, "--root", dir, "telemetry", "trail", "join-s", "--since", "1d")
	for _, want := range []string{"session join-session · 3 searches · 3 shown from a search · 0 shown otherwise", "q:" + q1 + "  ", "hits  \"fixture teardown\"", "not in its listing  +0s  (flag)", "→ " + seventh + "  rank 7  +0s  (session)"} {
		if code != 0 || !strings.Contains(trail, want) {
			t.Fatalf("trail (%d) lacks %q:\n%s", code, want, trail)
		}
	}
	cur, _, code := run(t, "--root", dir, "--format", "json", "telemetry", "trail", "--since", "1d")
	if code != 0 || !strings.Contains(cur, `"session":"join-session"`) {
		t.Fatalf("trail of the current session (%d): %s", code, cur)
	}
	if _, _, code := run(t, "--root", dir, "telemetry", "trail", "nope"); code != fail.Partial {
		t.Fatalf("unknown session: %d", code)
	}
	stats, _, _ := run(t, "--root", dir, "telemetry", "stats", "--since", "1d")
	if !strings.Contains(stats, "show        3 shown · 3 joined to a search (100.0%) · median rank 1") {
		t.Fatalf("stats:\n%s", stats)
	}
}

// With telemetry off there is nothing to join, so no id is printed.
func TestNoQIDWithoutTelemetry(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	cfg := filepath.Join(dir, ".strata", "config.toml")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, append(raw, []byte("\n[telemetry]\nenabled = false\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code := run(t, "--root", dir, "search", "fixture teardown")
	if code != 0 || strings.Contains(out, "q:") {
		t.Fatalf("listing (%d):\n%s", code, out)
	}
}

func TestTelemetryPruneDryRunAndSplit(t *testing.T) {
	t.Parallel()
	dir := telemetryInstance(t)
	out, _, code := run(t, "--root", dir, "telemetry", "prune", "--dry-run")
	if code != 0 || !strings.Contains(out, "would prune 1 event before 2026-10-08 (days kept as counts: 1)") || !strings.Contains(out, "delete   .strata/telemetry/2026-03.jsonl") {
		t.Fatalf("dry prune (%d):\n%s", code, out)
	}
	out, _, code = run(t, "--root", dir, "telemetry", "split", "--dry-run")
	if code != 0 || !strings.Contains(out, "would split .strata/telemetry/2026-11.jsonl: 10 lines into 2 daily files (2026-11-01 to 2026-11-02), 0 undated") {
		t.Fatalf("dry split (%d):\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, ".strata", "telemetry", "2026-03.jsonl")); err != nil {
		t.Fatal("a dry run deleted a file")
	}
	if _, _, code := run(t, "--root", dir, "telemetry", "split"); code != 0 {
		t.Fatalf("split: %d", code)
	}
	stats, _, _ := run(t, "--root", dir, "telemetry", "stats", "--since", "365d")
	if !strings.Contains(stats, "11 events · 3 sessions") {
		t.Fatalf("stats after split:\n%s", stats)
	}
	if _, _, code := run(t, "--root", dir, "-q", "telemetry", "prune"); code != 0 {
		t.Fatalf("prune: %d", code)
	}
	stats, _, _ = run(t, "--root", dir, "telemetry", "stats", "--since", "365d")
	if !strings.Contains(stats, "10 events · 2 sessions") || !strings.Contains(stats, "rolled up   days past retention, kept as counts: 1 (1 event)") {
		t.Fatalf("stats after prune:\n%s", stats)
	}
	js, _, _ := run(t, "--root", dir, "--format", "json", "telemetry", "split", "--dry-run")
	if !strings.Contains(js, `"files":[]`) {
		t.Fatalf("split json: %s", js)
	}
}
