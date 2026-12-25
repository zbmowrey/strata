package garden

import (
	"fmt"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
)

// planned counts the conflicts planned for one shard per body, all in one topic.
func planned(t *testing.T, bodies ...string) int {
	t.Helper()
	recs := make([]*index.Record, 0, len(bodies))
	for i, b := range bodies {
		id := fmt.Sprintf("note-%d", i)
		recs = append(recs, fixShard{Title: id, Type: "fact", Body: b}.record(id, "ops/labs", []string{"lab", "grade"}))
	}
	r := &run{inst: &config.Instance{Config: config.Default()}, plan: &Plan{}, data: &corpusData{shards: recs}}
	if err := r.conflicts(); err != nil {
		t.Fatal(err)
	}
	return len(r.plan.Tasks)
}

func TestConflictsOtherRecord(t *testing.T) {
	t.Parallel()
	series := make([]string, 0, minSeries)
	for i := range minSeries {
		series = append(series, fmt.Sprintf("The evidence grade recorded for L-%03d C", i))
	}
	if n := planned(t, series...); n != 0 {
		t.Errorf("grades of different records: %d conflicts, want 0", n)
	}
	// Under the bar the prefix may be a family of values.
	if n := planned(t, series[:minSeries-1]...); n == 0 {
		t.Error("a prefix with few numbers was taken for a series of records")
	}
	if n := planned(t, append([]string{"Nightly database backups are encrypted with AES-128", "Nightly database backups are encrypted with AES-256"}, series...)...); n != 1 {
		t.Errorf("AES-128 against AES-256: %d conflicts, want 1", n)
	}
	for name, pair := range map[string][2]string{
		"value":    {"Lab L-001 kept its replay cache warm for 5 days", "Lab L-001 kept its replay cache warm for 9 days"},
		"polarity": {"The replay result of lab L-001 holds under load", "The replay result of lab L-001 does not hold under load"},
		"one side": {"The replay result of lab L-001 holds under load", "The replay result of the lab does not hold under load"},
	} {
		if n := planned(t, append([]string{pair[0], pair[1]}, series...)...); n != 1 {
			t.Errorf("%s: %d conflicts about one record, want 1", name, n)
		}
	}
}

func TestRestatedRatios(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"A correct answer cost 1.46 times the tokens from HTML", "Tokens per correct answer were 0.98 times Markdown's", false},
		{"Failed webhook delivery is retried 3 times", "Webhook delivery gives up when retried 5 times", true},
	} {
		if got := restated(parseStatement(tc.a), parseStatement(tc.b)); got != tc.want {
			t.Errorf("restated(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
