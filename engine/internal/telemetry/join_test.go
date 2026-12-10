package telemetry

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
)

func TestQID(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 10, 1, 2, 3, 4, time.UTC)
	a, b, c := QID(at, "x"), QID(at, "y"), QID(at.Add(time.Nanosecond), "x")
	if len(a) != QIDLen || a == b || a == c || a != QID(at, "x") {
		t.Fatalf("qids %q %q %q", a, b, c)
	}
	for _, r := range a + b + c {
		if (r < 'a' || r > 'z') && (r < '2' || r > '7') {
			t.Fatalf("qid alphabet: %q", r)
		}
	}
}

func TestJoin(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	inst := &config.Instance{Root: root, Config: config.Default()}
	clock := time.Date(2026, 12, 9, 23, 50, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	search := func(session, qid string, ids ...string) {
		t.Helper()
		top, more := ids, []string{}
		if len(ids) > 5 {
			top, more = ids[:5], ids[5:]
		}
		if err := New(inst, now).WithSession(session).Emit("search", map[string]any{"qid": qid, "top_ids": top, "more_ids": more, "query": "q " + qid}); err != nil {
			t.Fatal(err)
		}
		if err := RememberSearch(inst, session, clock, qid, top, more); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(time.Minute)
	}
	search("s1", "q1aaa", "a", "b", "c")
	search("s2", "q2aaa", "a", "z")
	search("s1", "q3aaa", "d", "e", "f", "g", "h", "i", "b")
	search("s1", "q4aaa", "x")
	clock = clock.Add(10 * time.Minute) // past midnight: the searches are in yesterday's file
	got := func(session, explicit, how string, ids ...string) string {
		return fmt.Sprint(Join(inst, session, ids, explicit, how, clock))
	}
	for _, c := range []struct{ name, got, want string }{
		// b: the latest search of s1 that listed it (rank 7, from more_ids), not the latest search.
		{"session", got("s1", "", "", "a", "b#sec", "i", "nope"), "[{a q1aaa session 1} {b#sec q3aaa session 7} {i q3aaa session 6}]"},
		{"other session", got("s2", "", "", "a", "b"), "[{a q2aaa session 1}]"},
		{"explicit", got("s1", "q1aaa", HowFlag, "b", "x"), "[{b q1aaa flag 2} {x q1aaa flag 0}]"},
		{"explicit, no session", got("", "q2aaa", HowEnv, "z"), "[{z q2aaa env 2}]"},
		{"stale explicit falls back", got("s1", "zzzzz", HowEnv, "x"), "[{x q4aaa session 1}]"},
		{"no session", got("", "", "", "a"), "[]"},
		{"unknown session", got("s9", "", "", "a"), "[]"},
	} {
		if c.got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, c.got, c.want)
		}
	}
	// The session files are a cache: Prune drops the idle ones, keeps the fresh.
	files := func() int {
		got, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(JoinDir), "*.jsonl"))
		return len(got)
	}
	if _, err := Prune(inst, time.Now(), true); err != nil || files() != 2 {
		t.Fatalf("dry prune touched the session files: %v %d", err, files())
	}
	if _, err := Prune(inst, time.Now(), false); err != nil || files() != 2 {
		t.Fatalf("prune removed fresh session files: %v %d", err, files())
	}
	// Older than the window: not joined.
	if late := fmt.Sprint(Join(inst, "s1", []string{"a"}, "", "", clock.Add(25*time.Hour))); late != "[]" {
		t.Errorf("past the window: %s", late)
	}
	if _, err := Prune(inst, time.Now().Add(25*time.Hour), false); err != nil || files() != 0 {
		t.Fatalf("prune kept idle session files: %v %d", err, files())
	}
	if RememberSearch(inst, "", clock, "q9aaa", nil, nil) != nil || files() != 0 {
		t.Fatal("a search without a session was remembered")
	}
	inst.Config.Telemetry.Enabled = false
	if off := Join(inst, "s1", []string{"a"}, "", "", clock); len(off) != 0 {
		t.Errorf("telemetry off: %v", off)
	}
}

func TestTrail(t *testing.T) {
	t.Parallel()
	at := func(minute int) time.Time { return time.Date(2026, 12, 10, 10, minute, 0, 0, time.UTC) }
	ids := func(xs ...string) []any {
		out := make([]any, len(xs))
		for i, x := range xs {
			out[i] = x
		}
		return out
	}
	recs := []Record{
		{Name: "search", Session: "sess-a1", Time: at(0), Fields: map[string]any{"qid": "q1aaa", "query": "one", "top_ids": ids("a", "b"), "n_results": 2.0}},
		{Name: "search", Session: "sess-a1", Time: at(1), Fields: map[string]any{"qid": "q2aaa", "query": "two", "top_ids": ids("c"), "more_ids": ids("d"), "n_results": 9.0}},
		{Name: "search", Session: "sess-b2", Time: at(2), Fields: map[string]any{"query": "other session", "top_ids": ids("a")}},
		{Name: "show", Session: "sess-a1", Time: at(3), Fields: map[string]any{"ids": ids("a", "zz"), "from": []any{map[string]any{"id": "a", "qid": "q1aaa", "rank": 1.0, "how": "session"}}}},
		{Name: "show", Session: "sess-a1", Time: at(4), Fields: map[string]any{"ids": ids("d#sec")}}, // an old event: inferred
		{Name: "show", Session: "sess-a1", Time: at(5), Fields: map[string]any{"ids": ids("b"), "from": []any{map[string]any{"id": "b", "qid": "gone1", "rank": 2.0, "how": "flag"}}}},
	}
	if got := SessionsMatching(recs, "sess-"); len(got) != 2 || len(SessionsMatching(recs, "sess-a")) != 1 {
		t.Fatalf("sessions %v", got)
	}
	tr := BuildTrail(recs, "sess-a1")
	if len(tr.Searches) != 2 || len(tr.Searches[0].Opened) != 1 || tr.Searches[0].Opened[0].ID != "a" || tr.Searches[0].Opened[0].Rank != 1 {
		t.Fatalf("first search %+v", tr.Searches)
	}
	if o := tr.Searches[1].Opened; len(o) != 1 || o[0].ID != "d#sec" || o[0].Rank != 2 || o[0].How != "inferred" {
		t.Fatalf("inferred %+v", o)
	}
	if len(tr.Unjoined) != 2 || tr.Unjoined[0].ID != "zz" || tr.Unjoined[1].ID != "b" {
		t.Fatalf("unjoined %+v", tr.Unjoined)
	}
}
