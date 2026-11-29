package search

import (
	"slices"
	"testing"
)

// TestSkipCountsIdentical checks that skipping counts leaves
// hits, scores and totals unchanged (know R-26 O7).
func TestSkipCountsIdentical(t *testing.T) {
	t.Parallel()
	_, ix := openFixture(t)
	plain := New(ix)
	quick := New(ix)
	quick.cfg.SkipCounts = true
	for _, q := range []string{
		"how do I roll back a failed migration", "alembic pgbouncer rollback", "deploy kubernetes helm canary",
		"tag:database review checklist", "nothing matches xyzzy plugh",
	} {
		a, b := query(t, plain, q, 10), query(t, quick, q, 10)
		if !slices.Equal(ids(a.Hits), ids(b.Hits)) || a.Total != b.Total {
			t.Fatalf("%q: %v (total %d) != %v (total %d)", q, ids(b.Hits), b.Total, ids(a.Hits), a.Total)
		}
		for i := range a.Hits {
			if a.Hits[i].Score != b.Hits[i].Score {
				t.Fatalf("%q: score of %s differs", q, a.Hits[i].ID)
			}
		}
	}
}
