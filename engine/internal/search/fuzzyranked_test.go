package search

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestMissingWords(t *testing.T) {
	t.Parallel()
	_, ix := openFixture(t)
	s := New(ix)
	got := s.missingWords(context.Background(), []string{"flaky-test-quarnatine", "pipeline", "zz"})
	if !slices.Equal(got, []string{"quarnatine"}) {
		t.Fatalf("missingWords = %v, want [quarnatine]", got)
	}
}

// TestFuzzyRankedFindsTypo checks that a misspelled id still ranks its
// document first with ranked candidate selection (know R-26 O9).
func TestFuzzyRankedFindsTypo(t *testing.T) {
	t.Parallel()
	_, ix := openFixture(t)
	s := New(ix)
	s.cfg.FuzzyRanked = true
	for q, want := range map[string]string{"flaky-test-quarnatine": "flaky-test-quarantine", "hanging-test-diagnosys": "hanging-test-diagnosis"} {
		res := query(t, s, q, 5)
		if len(res.Hits) == 0 || res.Hits[0].ID != want {
			t.Fatalf("%q: hits %v, want %s first", q, ids(res.Hits), want)
		}
	}
}

func TestFuzzySQLRanked(t *testing.T) {
	t.Parallel()
	w := &where{driveTag: "x"}
	q, args := fuzzySQL(w, true)
	if !strings.Contains(q, "ORDER BY m.s, k.id LIMIT 400") || args != nil {
		t.Fatalf("ranked fuzzy SQL should rank and ignore the drive: %s %v", q, args)
	}
	if q, args := fuzzySQL(w, false); strings.Contains(q, "rank") || !strings.Contains(q, "ORDER BY d.id LIMIT 400") || len(args) != 1 {
		t.Fatalf("unranked fuzzy SQL changed: %s %v", q, args)
	}
}

// TestFuzzyRankedScoresMissingWordOnly checks that a correctly spelled word
// in a typo query does not pull a wrong name above the misspelled target.
func TestFuzzyRankedScoresMissingWordOnly(t *testing.T) {
	t.Parallel()
	_, ix := openFixture(t)
	s := New(ix)
	s.cfg.FuzzyRanked = true
	res := query(t, s, "quarnatine flaky", 5)
	if len(res.Hits) == 0 || res.Hits[0].ID != "flaky-test-quarantine" {
		t.Fatalf("hits %v, want flaky-test-quarantine first", ids(res.Hits))
	}
}

// TestFuzzyRankedSkipsTypoStageWithoutMissingWord checks that a short result
// set is not padded with near-name matches when every word is spelled right.
func TestFuzzyRankedSkipsTypoStageWithoutMissingWord(t *testing.T) {
	t.Parallel()
	_, ix := openFixture(t)
	s := New(ix)
	s.cfg.FuzzyRanked = true
	req := Request{Limit: 10}
	if s.wantFuzzy(context.Background(), req, 0) {
		t.Fatal("no query words: the typo stage must not run")
	}
}
