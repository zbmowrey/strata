package search

import (
	"slices"

	"github.com/zbmowrey/strata/engine/internal/corpus"
)

// Notes outnumber scripts many times over, so a mixed listing buries the
// script that does what the query asks: know ERG-2949 found it in the first
// five of 21 of 89 everyday requests, against 76 when only scripts were
// searched. Scripts therefore have vectors too, but one competes with the
// notes only when it fits the query, and only the best one does. The three limits were chosen on half of
// those requests and of know's judged questions, and checked on the rest.
const (
	// scriptMinCosine is the least similarity to the query. Below it lie the
	// requests no script serves.
	scriptMinCosine = 0.61
	// scriptMaxBehind is how far the script's cosine may trail the best note's.
	scriptMaxBehind = 0.08
	// scriptMinBM25 is the least share of the best lexical score.
	scriptMinBM25 = 0.4
	// scriptRow is the lowest row the picked script takes.
	scriptRow = 5
)

func isScript(h *Hit) bool { return h.Kind == string(corpus.Script) }

// scriptPick is the script that best fits a query.
type scriptPick struct {
	hit    *Hit
	rank   int // the place its cosine would take in the notes' dense list
	cosine float32
}

// pickScript returns the best script that fits the query, nil when none does,
// by its ranks among the scripts. notes and scripts are in cosine order and
// notes is not empty; lex is the whole lexical list. A script that does not
// fit and shares only some of the query's words is marked unfit, which drops
// it. One without a vector yet ranks by its words alone.
func pickScript(notes, scripts []denseHit, lex []Hit) *scriptPick {
	cosRank := make(map[int64]int, len(scripts))
	for i, d := range scripts {
		cosRank[d.rowid] = i + 1
	}
	best := 0.0
	for i := range lex {
		best = min(best, lex[i].bm25)
	}
	var pick *scriptPick
	top, lexRank := 0.0, 0
	for i := range lex {
		h := &lex[i]
		if !isScript(h) {
			continue
		}
		lexRank++
		cr, ok := cosRank[h.rowid]
		if !ok {
			continue
		}
		d := scripts[cr-1]
		if !fits(d, notes[0], h.bm25, best) {
			h.unfit = h.relaxed && !h.Exact
			continue
		}
		if score := statusOf(h) * (1/float64(rrfK+lexRank) + 1/float64(rrfK+cr)); score > top {
			pick, top = &scriptPick{hit: h, cosine: d.cosine}, score
		}
	}
	if pick == nil {
		return nil
	}
	pick.rank = 1
	for _, n := range notes {
		if n.cosine > pick.cosine {
			pick.rank++
		}
	}
	return pick
}

// fuse gives the picked script the dense contribution of its rank. The notes
// keep their own ranks, so their order does not depend on it. It returns order
// with the script appended when it lies below the lexical pool.
func (p *scriptPick) fuse(d *Dense, byRow map[int64]*Hit, fused map[int64]float64, order []int64) []int64 {
	if p == nil {
		return order
	}
	h := p.hit
	if _, ok := byRow[h.rowid]; !ok {
		byRow[h.rowid] = h
		order = append(order, h.rowid)
	}
	fused[h.rowid] += d.DenseWeight * statusOf(h) / float64(d.K+p.rank)
	h.reserved = !h.Exact
	if h.Explain != nil {
		h.Explain.DenseRank, h.Explain.Cosine, h.Explain.Reserved = p.rank, round(float64(p.cosine), 4), h.reserved
	}
	return order
}

// fits reports whether a script matches the query by meaning, beside the best
// note, and by words, beside the best lexical score (bm25 is negative).
func fits(script, note denseHit, bm25, best float64) bool {
	return script.cosine >= scriptMinCosine && script.cosine >= note.cosine-scriptMaxBehind && bm25 < 0 && bm25 <= scriptMinBM25*best
}

// cutListing cuts hits to limit. The reserved script is an extra row, at its
// own rank or at scriptRow when it ranks lower (last in a shorter listing), so
// it never costs a note its place.
func cutListing(hits []Hit, limit int) []Hit {
	at := slices.IndexFunc(hits, func(h Hit) bool { return h.reserved })
	if at < 0 {
		return hits[:min(len(hits), limit)]
	}
	script := hits[at]
	rest := slices.Delete(slices.Clone(hits), at, at+1)
	rest = rest[:min(len(rest), limit)]
	return slices.Insert(rest, min(at, scriptRow-1, len(rest)), script)
}
