package search

import (
	"slices"
	"strings"
	"testing"
)

func TestNamesProject(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		query, slug string
		want        bool
	}{
		{"what did ci-flake decide", "ci-flake", true},
		{"what did CI flake decide", "ci-flake", true},
		{"flake in ci", "ci-flake", false},
		{"ci teardown flake", "ci-flake", false},
		{"teardown -ci-flake", "ci-flake", false},
		{"tube download fails", "tube", false},
		{"tube project next step", "tube", true},
		{"where is project tube", "tube", true},
		{"project notes on tube", "tube", false},
		{"youtube project", "tube", false},
		{"anything", "", false},
	} {
		q, err := Parse(tc.query)
		if err != nil {
			t.Fatal(err)
		}
		if got := namesProject(queryTokens(q), scopeTokens(tc.slug)); got != tc.want {
			t.Errorf("%q names %q = %v, want %v", tc.query, tc.slug, got, tc.want)
		}
	}
}

// Project records have no vectors, so shards outrank them in a fused search
// unless the query names the project (know L-187, L-190).
func TestDenseNamedProject(t *testing.T) {
	t.Parallel()
	s := denseFixture(t)
	project := func(h Hit) bool { return h.Kind == "project" }

	plain := query(t, s, "why does teardown hang after raising the timeout", 5)
	if plain.Dense == nil || plain.Dense.Gate != GateRelaxed {
		t.Fatalf("want a relaxed dense search: %+v", plain.Dense)
	}
	if slices.ContainsFunc(plain.Hits[:2], project) {
		t.Fatalf("unnamed project leads the shards: %v", ids(plain.Hits))
	}

	q, err := Parse("in ci-flake why does teardown hang after raising the timeout")
	if err != nil {
		t.Fatal(err)
	}
	named, err := s.Search(t.Context(), Request{Query: q, Limit: 10, Explain: true, Scope: Scope{Today: today}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(named.Hits[:2], project) || !slices.ContainsFunc(named.Hits, func(h Hit) bool { return h.Kind == "shard" }) {
		t.Fatalf("named project records should lead beside shards: %v", ids(named.Hits))
	}
	var ranks []int
	for _, h := range named.Hits {
		if h.Explain.ProjectRank > 0 {
			ranks = append(ranks, h.Explain.ProjectRank)
			if !project(h) || !strings.HasPrefix(h.ID, "ci-flake") {
				t.Errorf("%s is not a ci-flake record", h.ID)
			}
		}
	}
	slices.Sort(ranks)
	if !slices.Equal(ranks, []int{1, 2, 3}) {
		t.Errorf("named project ranks = %v, want 1 to %d", ranks, namedPool)
	}
}
