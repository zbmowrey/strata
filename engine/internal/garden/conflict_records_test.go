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

// TestConflictsRecordCodes: a code of a numbered series is not a value, and
// statements that cite different records still clash on what they claim.
func TestConflictsRecordCodes(t *testing.T) {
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
	// Codes written as one word are codes too, also when one leaves out the prefix.
	for _, join := range []string{"L-%03d/L-%03d", "L-%03d/%03d", "L-%03d..L-%03d", "L-%03d–L-%03d", "L-%03d+L-%03d"} {
		a, b := fmt.Sprintf(join, 1, 2), fmt.Sprintf(join, 3, 4)
		if n := planned(t, append([]string{"The evidence grade recorded for " + a + " C", "The evidence grade recorded for " + b + " C"}, series...)...); n != 0 {
			t.Errorf("grades of %s and %s: %d conflicts, want 0", a, b, n)
		}
	}
	for name, pair := range map[string][2]string{
		"joined family":  {"Nightly database backups are encrypted with AES-128/AES-192", "Nightly database backups are encrypted with AES-256/AES-512"},
		"joined cited":   {"The API request timeout is 60 seconds (L-001/L-002)", "The API request timeout is 90 seconds (L-003/L-004)"},
		"code and value": {"The replay cache of the lab runs on L-001/v2", "The replay cache of the lab runs on L-001/v3"},
		"small family":   {"Nightly database backups are encrypted with AES-128", "Nightly database backups are encrypted with AES-256"},
		"cited value":    {"The API request timeout is 60 seconds (L-001)", "The API request timeout is 90 seconds (L-002)"},
		"cited polarity": {"Webhook retries are enabled by default (L-001)", "Webhook retries are disabled by default (L-002)"},
		"since":          {"Since L-001 the nightly backup keeps 7 days of dumps", "Since L-002 the nightly backup keeps 30 days of dumps"},
		"one record":     {"Lab L-001 kept its replay cache warm for 5 days", "Lab L-001 kept its replay cache warm for 9 days"},
	} {
		if n := planned(t, append([]string{pair[0], pair[1]}, series...)...); n != 1 {
			t.Errorf("%s: %d conflicts, want 1", name, n)
		}
	}
}
