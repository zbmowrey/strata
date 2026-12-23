package search

import (
	"slices"

	"github.com/zbmowrey/strata/engine/internal/config"
)

// Weights of search.fusion = "blend", measured in know L-188 (nDCG@10 +0.021
// on the gate suite and +0.084 on a sealed set against rule G5).
const (
	blendLexWeight   = 0.7
	blendDenseWeight = 0.3
)

// fusion gives what the i-th (0-based) entry of each fused list adds to its
// document's score. m is the document's status multiplier, which the lexical
// score already carries.
type fusion struct {
	lex          func(i int) float64
	dense, named func(i int, m float64) float64
}

// setRule records the weights and gate of the configured fusion rule for lex.
func (d *Dense) setRule(rule string, lex []Hit) {
	d.Gate = GateRelaxed
	if slices.ContainsFunc(lex, func(h Hit) bool { return !h.relaxed }) {
		d.Gate = GateStrict
	}
	if rule == config.FusionBlend {
		d.Fusion, d.LexWeight, d.DenseWeight = rule, blendLexWeight, blendDenseWeight
		return
	}
	d.K, d.LexWeight, d.DenseWeight = rrfK, 1, 1
	if d.Gate == GateRelaxed {
		d.DenseWeight = relaxedDenseWeight
	}
}

// terms returns the contributions under the rule set by setRule.
func (d *Dense) terms(lex []Hit, dense []denseHit) fusion {
	if d.Fusion == config.FusionBlend {
		return d.blendTerms(lex, dense)
	}
	byRank := func(i int, m float64) float64 { return d.DenseWeight * m / float64(d.K+i+1) }
	return fusion{
		lex:   func(i int) float64 { return d.LexWeight / float64(d.K+i+1) },
		dense: byRank,
		named: byRank,
	}
}

// blendTerms scales the lexical scores and the cosines each to 0..1 over
// their list. Project records have no cosine, so a named project's record
// earns the dense share by its place among them: all of it for the first,
// then falling as in rule G5.
func (d *Dense) blendTerms(lex []Hit, dense []denseHit) fusion {
	raws, cosines := make([]float64, len(lex)), make([]float64, len(dense))
	for i := range lex {
		raws[i] = lex[i].raw
	}
	for i := range dense {
		cosines[i] = float64(dense[i].cosine)
	}
	// Exact matches lead the list whatever their score, so they set no end.
	first := max(0, slices.IndexFunc(lex, func(h Hit) bool { return !h.Exact }))
	lexScaled, denseScaled := scale(raws, first), scale(cosines, 0)
	return fusion{
		lex:   func(i int) float64 { return d.LexWeight * lexScaled[i] },
		dense: func(i int, m float64) float64 { return m * (d.DenseWeight * denseScaled[i]) },
		named: func(i int, m float64) float64 { return m * d.DenseWeight * (rrfK + 1) / float64(rrfK+i+1) },
	}
}

// scale maps xs, a list's scores in listing order, to 0..1 from its last
// entry to its entry first. Lists sort by rounded scores, so an entry can pass
// the ends by a hair; know L-188 measured it this way. Equal ends scale to 1.
func scale(xs []float64, first int) []float64 {
	out := make([]float64, len(xs))
	for i, x := range xs {
		out[i] = 1
		if lo, hi := xs[len(xs)-1], xs[first]; hi > lo {
			out[i] = (x - lo) / (hi - lo)
		}
	}
	return out
}
