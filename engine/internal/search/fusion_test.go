package search

import (
	"math"
	"slices"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
)

func TestScale(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in    []float64
		first int
		want  []float64
	}{
		{[]float64{}, 0, []float64{}},
		{[]float64{0.4}, 0, []float64{1}},
		{[]float64{2, 2}, 0, []float64{1, 1}},
		{[]float64{5, 3, 1}, 0, []float64{1, 0.5, 0}},
		{[]float64{1, 5, 3, 1}, 1, []float64{0, 1, 0.5, 0}}, // a low exact match leads
	} {
		if got := scale(tc.in, tc.first); !slices.Equal(got, tc.want) {
			t.Errorf("scale(%v, %d) = %v, want %v", tc.in, tc.first, got, tc.want)
		}
	}
}

func TestFusionTerms(t *testing.T) {
	t.Parallel()
	lex := []Hit{{raw: 0.9, relaxed: true}, {raw: 0.6, relaxed: true}, {raw: 0.5, relaxed: true}}
	dense := []denseHit{{cosine: 0.75}, {cosine: 0.5}, {cosine: 0.25}}
	near := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	var g5 Dense
	g5.setRule(config.FusionG5, lex)
	if g5.Gate != GateRelaxed || g5.K != rrfK || g5.DenseWeight != relaxedDenseWeight || g5.Fusion != "" {
		t.Fatalf("g5: %+v", g5)
	}
	f := g5.terms(lex, dense)
	near("g5 lexical", f.lex(1), 1.0/7)
	near("g5 dense", f.dense(1, 0.5), 5*0.5/7)
	near("g5 named", f.named(0, 1), 5.0/6)

	var blend Dense
	blend.setRule(config.FusionBlend, lex)
	if blend.Gate != GateRelaxed || blend.LexWeight != 0.7 || blend.DenseWeight != 0.3 || blend.Fusion != "blend" {
		t.Fatalf("blend: %+v", blend)
	}
	f = blend.terms(lex, dense)
	near("blend best lexical", f.lex(0), 0.7)
	near("blend second lexical", f.lex(1), 0.7*0.25)
	near("blend last lexical", f.lex(2), 0)
	near("blend dense", f.dense(1, 0.5), 0.3*0.5*0.5)
	exact := append([]Hit{{raw: 0.1, Exact: true}}, lex...)
	near("blend lexical behind an exact match", blend.terms(exact, dense).lex(1), 0.7)
	near("blend first named", f.named(0, 1), 0.3)
	near("blend second named", f.named(1, 1), 0.3*6/7)
}

// The setting reaches the search: other weights, exact matches still first.
func TestDenseBlend(t *testing.T) {
	t.Parallel()
	s := denseFixture(t)
	s.cfg.Fusion = config.FusionBlend
	res := query(t, s, "undo previous", 5)
	if res.Dense == nil || res.Dense.Fusion != config.FusionBlend || res.Dense.LexWeight != 0.7 || res.Dense.DenseWeight != 0.3 {
		t.Fatalf("dense info: %+v", res.Dense)
	}
	if len(res.Hits) != 5 || res.Hits[0].Score != 1 {
		t.Fatalf("hits: %+v", res.Hits)
	}
	if res = query(t, s, "deploy-flow", 5); !res.Hits[0].Exact || res.Hits[0].ID != "deploy-flow" {
		t.Fatalf("exact match lost its place: %v", ids(res.Hits))
	}
}
