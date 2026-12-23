package garden

import (
	"slices"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
)

func TestParseStatement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		text  string
		words []string
		vals  []value
		neg   bool
	}{
		{"Queue workers restart after every deploy", []string{"before", "deploy", "queue", "restart", "worker"}, nil, true},
		{"Workers don't restart", []string{"restart", "worker"}, nil, true},
		{"Workers can’t restart", []string{"restart", "worker"}, nil, true},
		{"Compression is disabled, not enabled", []string{"compression", "enabled"}, nil, false},
		{"Sessions expire after 30 minutes", []string{"before", "expire", "session"}, []value{{"30", "minute"}}, true},
		{"Runs PostgreSQL 15 on every cluster", []string{"cluster", "postgresql", "run"}, []value{{"15", ""}}, false},
		{"The backup starts at 02:00 UTC", []string{"backup", "start"}, []value{{"02:00", "utc"}}, false},
		{"Use `use-flash-toast` per [[some-shard]] (spec §4)", []string{"`use-flash-toast", "spec", "use"}, nil, false},
		{"Pool `max_size=20` retries", []string{"`max_size=20", "pool", "retry"}, nil, false},
	} {
		s := parseStatement(tc.text)
		if !slices.Equal(s.words, tc.words) || !slices.Equal(s.vals, tc.vals) || s.neg != tc.neg {
			t.Errorf("%q: got words %v vals %v neg %v; want %v %v %v", tc.text, s.words, s.vals, s.neg, tc.words, tc.vals, tc.neg)
		}
	}
}

func TestStatements(t *testing.T) {
	t.Parallel()
	rec := &index.Record{
		Title:   "Cache lifetime defaults",
		Summary: "Pages are cached for 300 seconds. Lookups stay cached for a day, never longer.",
		Body:    "## Defaults stay here and are skipped\n- Rendered pages are cached briefly\n```\ncached pages are cached in code\n```\n| Pages | cached | forever |\n",
	}
	var got []string
	for _, s := range statements(rec, 2) {
		got = append(got, s.text)
	}
	want := []string{"Cache lifetime defaults", "Pages are cached for 300 seconds", "Lookups stay cached for a day", "Rendered pages are cached briefly", "Pages   cached   forever"}
	if !slices.Equal(got, want) {
		t.Errorf("statements:\n got %q\nwant %q", got, want)
	}
}

func TestSameClaimAndValues(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	m := matcherOf(&cfg.Garden)
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"Use Redis for the session cache", "Never use Redis for the session cache", true},
		{"The pipeline caches the dependency directory between runs", "The pipeline never caches the dependency directory", true},
		{"Queue workers log every job start", "Queue workers do not log job payloads", false},
		{"Redis memory limit", "Redis logical databases", false},
		{"Pipeline caches dependency directory between nightly scheduled release runs", "The pipeline caches the dependency directory", false},
	} {
		if got := m.sameClaim(parseStatement(tc.a), parseStatement(tc.b)); got != tc.same {
			t.Errorf("sameClaim(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.same)
		}
	}
	for _, tc := range []struct {
		a, b []value
		want bool
	}{
		{[]value{{"60", "second"}}, []value{{"90", "second"}}, true},
		{[]value{{"30", "minute"}}, []value{{"8", "hour"}}, true},
		{[]value{{"20", ""}}, []value{{"22", "since"}}, true},
		{[]value{{"120", "second"}}, []value{{"200", "mb"}}, false},
		{[]value{{"80", ""}, {"443", ""}}, []value{{"443", ""}}, false},
		{[]value{{"15", ""}}, nil, false},
	} {
		if got := valuesDiffer(tc.a, tc.b); got != tc.want {
			t.Errorf("valuesDiffer(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestRestated(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, a, b string
		want       bool
	}{
		{"reworded", "Ledger remembers idempotency ids for 36 hours", "Ledger idempotency window is 60 hours", true},
		{"units of one class", "Webhook signatures expire in 5 minutes", "Lifetime of a webhook signature: 2 hours", true},
		{"same value", "Ledger remembers idempotency ids for 36 hours", "Ledger idempotency window is 36 hours", false},
		{"no unit", "Relay lag alert fires at 5200 messages", "Relay lag alarm threshold: 1800", false},
		{"units of two classes", "Upload window is 30 seconds", "Upload window limit: 200 MB", false},
		{"one word swapped", "Gateway read timeout is 30 seconds", "Gateway write timeout is 60 seconds", false},
		{"one shared word", "Queue workers stop at 60 minutes", "Queue jobs retry in 5 minutes", false},
		{"polarity differs", "Ledger keeps idempotency ids for 36 hours", "Ledger never holds idempotency ids 60 hours", false},
	} {
		if got := restated(parseStatement(tc.a), parseStatement(tc.b)); got != tc.want {
			t.Errorf("%s: restated(%q, %q) = %v, want %v", tc.name, tc.a, tc.b, got, tc.want)
		}
	}
}

func TestConflictsScope(t *testing.T) {
	t.Parallel()
	shard := func(id, typ, status, title string, meta map[string]any) *index.Record {
		return &index.Record{ID: id, Kind: kindShard, Domain: "infra", Topic: "cache", Type: typ, Status: status, Title: title, Tags: []string{"cache", "redis"}, Meta: meta}
	}
	on, off := "Cache compression is enabled in production", "Cache compression is disabled in production"
	for _, tc := range []struct {
		name string
		a, b *index.Record
		want int
	}{
		{"contradiction", shard("a", "fact", "active", on, nil), shard("b", "standard", "active", off, nil), 1},
		{"reviewed compatible", shard("a", "fact", "active", on, map[string]any{"compatible_with": []any{"b"}}), shard("b", "fact", "active", off, nil), 0},
		{"reference is not a claim", shard("a", "reference", "active", on, nil), shard("b", "fact", "active", off, nil), 0},
		{"draft is not active", shard("a", "fact", "draft", on, nil), shard("b", "fact", "active", off, nil), 0},
		{"unrelated topic", shard("a", "fact", "active", on, nil), &index.Record{ID: "b", Kind: kindShard, Domain: "infra", Topic: "dns", Type: "fact", Status: "active", Title: off}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &run{inst: &config.Instance{Config: config.Default()}, plan: &Plan{}, data: &corpusData{shards: []*index.Record{tc.a, tc.b}}}
			if err := r.conflicts(); err != nil {
				t.Fatal(err)
			}
			if len(r.plan.Tasks) != tc.want {
				t.Fatalf("tasks %d, want %d: %+v", len(r.plan.Tasks), tc.want, r.plan.Tasks)
			}
			if tc.want == 1 && r.plan.Tasks[0].Evidence["differs"] != differsPolarity {
				t.Errorf("evidence %v", r.plan.Tasks[0].Evidence)
			}
		})
	}
}
