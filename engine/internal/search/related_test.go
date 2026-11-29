package search

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestRelated(t *testing.T) {
	t.Parallel()
	_, ix := openFixture(t)
	s := New(ix)
	today := time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC)
	hits, err := s.Related(context.Background(), "PgBouncer in transaction mode breaks prepared statements, and the the the", 3, today)
	if err != nil || len(hits) == 0 || hits[0].ID != "pgbouncer-transaction-mode" || len(hits) > 3 {
		t.Fatalf("%v %v", ids(hits), err)
	}
	for _, h := range hits {
		if h.Kind != "shard" {
			t.Errorf("non-shard hit %+v", h)
		}
	}
	if hits, err := s.Related(context.Background(), "a an the of it", 3, today); err != nil || hits != nil {
		t.Fatalf("stop words only: %v %v", hits, err)
	}
	// Long text: only the first relatedTerms distinct words query.
	long := "alpha beta gamma delta epsilon zeta theta iota kappa lambda omicron sigma pgbouncer"
	if hits, err := s.Related(context.Background(), long, 3, today); err != nil || slices.Contains(ids(hits), "pgbouncer-transaction-mode") {
		t.Fatalf("term cap: %v %v", ids(hits), err)
	}
	// The relevance floor: a shard sharing one word ("down") with the text
	// is not related; one sharing several is, even when it ranks lower.
	hits, err = s.Related(context.Background(), "pytest fixtures leak database connections unless torn down", 3, today)
	if err != nil || slices.Contains(ids(hits), "k8s-glossary-pdb") || !slices.Equal(ids(hits), []string{"pytest-fixture-teardown", "postgres-connection-pool", "pytest-parallel-xdist"}) {
		t.Fatalf("floor: %v %v", ids(hits), err)
	}
	if hits, err := s.Related(context.Background(), "down", 3, today); err != nil || !slices.Contains(ids(hits), "k8s-glossary-pdb") {
		t.Fatalf("a one-word text needs one shared word: %v %v", ids(hits), err)
	}
	if _, err := s.Related(context.Background(), "pgbouncer", MaxLimit+1, today); err == nil {
		t.Fatal("limit above MaxLimit")
	}
}
