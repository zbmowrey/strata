package garden

import (
	"os"
	"os/exec"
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
		{"Sessions expire after 30 minutes", []string{"expire", "session"}, []value{{"30", "minute"}}, false},
		{"Deploys start after 17:00 UTC", []string{"before", "deploy", "start"}, []value{{"17:00", "utc"}}, true},
		{"Backups start after 5 pm", []string{"backup", "before", "start"}, []value{{"5", "pm"}}, true},
		{"A 7-day window at 80% for 30s", []string{"window"}, []value{{"7", "day"}, {"80", "%"}, {"30", "s"}}, false},
		{"Deploys start after 8 a.m.", []string{"before", "deploy", "start"}, []value{{"8", "a.m"}}, true},
		{"Freeze begins after 22 December", []string{"before", "begin", "freeze"}, []value{{"22", "december"}}, true},
		{"Paging alerts fire after 3 failures", []string{"alert", "before", "fire", "paging"}, []value{{"3", "failure"}}, true},
		{"Max prod startup", []string{"maximum", "production", "start"}, nil, false},
		{"Gateway opens ports 80,443", []string{"gateway", "open", "port"}, []value{{"80", ""}, {"443", ""}}, false},
		{"Gateway opens ports 80,443 publicly", []string{"gateway", "open", "port"}, []value{{"80", ""}, {"443", "publicly"}}, false},
		{"Queue limit is 1,500", []string{"limit", "queue"}, []value{{"1500", ""}}, false},
		{"Links expire after 90 calendar days", []string{"day", "expire", "link"}, []value{{"90", "calendar"}}, false},
		{"Scanned 9,285 pairs in 1,234.5 ms", []string{"scanned"}, []value{{"9285", "pair"}, {"1234.5", "ms"}}, false},
		{"Flip rate over 10,000 resamples", []string{"flip", "over", "rate"}, []value{{"10000", "resample"}}, false},
		{"Runs Node 22 since the upgrade", []string{"node", "run", "since", "upgrade"}, []value{{"22", ""}}, false},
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

// TestUnitsRepeatable parses "ms" in fresh processes. The unit table is built
// once per process in map order, so a name written twice changes its meaning
// from run to run and never within one.
func TestUnitsRepeatable(t *testing.T) {
	t.Parallel()
	const child = "STRATA_TEST_UNITS_CHILD"
	if os.Getenv(child) != "" {
		if s := parseStatement("Probe timeout is 2000 ms"); valuesDiffer(s.vals, []value{{"2", "second"}}) {
			t.Fatalf("2000 ms is not 2 seconds: %+v", units["ms"])
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestUnitsRepeatable$")
		cmd.Env = append(os.Environ(), child+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("process %d: %v\n%s", i, err, out)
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
		{[]value{{"20", ""}}, []value{{"22", ""}}, true},
		{[]value{{"0.21", ""}}, []value{{"40", "%"}}, false},
		{[]value{{"3", "node"}}, []value{{"5", "node"}}, true},
		{[]value{{"3", "node"}}, []value{{"5", "replica"}}, false},
		{[]value{{"16", "logical"}}, []value{{"7", ""}}, false},
		{[]value{{"60", "minute"}}, []value{{"1", "hour"}}, false},
		{[]value{{"1.5", "h"}}, []value{{"90", "min"}}, false},
		{[]value{{"2", "gb"}}, []value{{"2048", "mb"}}, false},
		{[]value{{"2", "gb"}}, []value{{"2000", "mb"}}, false},
		{[]value{{"1", "year"}}, []value{{"12", "month"}}, false},
		{[]value{{"25", "month"}}, []value{{"2", "year"}}, true},
		{[]value{{"90", "day"}}, []value{{"3", "month"}}, false},
		{[]value{{"6", "week"}}, []value{{"3", "month"}}, true},
		{[]value{{"23", "hour"}}, []value{{"1", "day"}}, true},
		{[]value{{"58", "minute"}}, []value{{"1", "hour"}}, true},
		{[]value{{"1", "gb"}}, []value{{"1000000000", "byte"}}, false},
		{[]value{{"1", "gb"}}, []value{{"1010", "mb"}}, true},
		{[]value{{"2", "second"}}, []value{{"2000", "ms"}}, false},
		{[]value{{"100", "second"}}, []value{{"99", "second"}}, true},
		{[]value{{"80", "%"}}, []value{{"80", "percent"}}, false},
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
		{"after states a duration", "Webhook signatures expire after 5 minutes", "Lifetime of a webhook signature: 2 hours", true},
		{"one amount in two units", "Search index is rebuilt every 60 minutes", "Search index rebuilds run every 1 hour", false},
		{"interval and run time", "The search index is rebuilt every 24 hours", "A search index rebuild takes 40 minutes", false},
		{"lifetime and interval", "Backups of the ledger are kept for 14 days", "Ledger backups are verified every 3 days", false},
		{"counterpart qualifiers", "The gateway connect timeout is 5 seconds", "Gateway idle timeout for websockets is 60 seconds", false},
		{"synonym qualifiers", "Max upload size is 20 MB", "Upload size maximum: 50 MB", true},
		{"synonym swapped in place", "Prod backups are kept for 14 days", "Production backups are kept for 30 days", true},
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
