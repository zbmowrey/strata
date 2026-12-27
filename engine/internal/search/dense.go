package search

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/index"
)

// Dense fusion constants. Rule G5 (know R-11) gave the dense list weight 5
// when no lexical hit matched every query term. Any page holding all the
// terms, such as a generated hub, then re-ranked every other document, and
// the weight buried good lexical hits: equal weights rank better (know
// L-188, ERG-1907).
const (
	// DensePool is the depth of each list that is fused.
	DensePool = 50
	// rrfK is the reciprocal-rank-fusion constant.
	rrfK = 5
)

// How the lexical list matched. Reported by --explain; it changes no rank.
const (
	GateStrict  = "strict"  // some lexical hit came from the all-terms stage
	GateRelaxed = "relaxed" // only any-term (or no) lexical hits
)

// Dense describes one fused search for --explain and JSON output.
type Dense struct {
	Model       string  `json:"model"`
	Gate        string  `json:"gate"`
	K           int     `json:"k"`
	LexWeight   float64 `json:"lexical_weight"`
	DenseWeight float64 `json:"dense_weight"`
	Lexical     int     `json:"lexical"` // lexical hits fused
	Candidates  int     `json:"candidates"`
	EmbedMS     float64 `json:"embed_ms"`
}

// WithEmbedder enables dense retrieval fused with the lexical ranking. The
// caller decides when (search.dense, model installed, vectors indexed).
func (s *Searcher) WithEmbedder(e embed.Embedder) *Searcher {
	s.emb = e
	return s
}

// denseQuery is the text to embed for q: its positive terms in order, or ""
// when dense retrieval does not apply (disabled, or a filter-only listing).
func (s *Searcher) denseQuery(q Query) string {
	if s.emb == nil {
		return ""
	}
	var words []string
	for _, g := range q.Groups {
		if g.Neg {
			continue
		}
		for _, t := range g.Alts {
			words = append(words, t.Text)
		}
	}
	return strings.TrimSpace(strings.Join(words, " "))
}

// denseHit is one vector-ranked document.
type denseHit struct {
	rowid  int64
	id     string
	cosine float32
}

// fuse merges the lexical hits with the dense top DensePool by
// reciprocal-rank fusion with k = 5 and equal weights. The records of a
// project the query names are a third list with the dense weight (named.go).
// Exact id/alias matches stay first. Scores become the fused score relative
// to the best (1.00).
func (s *Searcher) fuse(ctx context.Context, req Request, w *where, text string, lex []Hit) ([]Hit, *Dense, error) {
	start := time.Now()
	qv := s.emb.EmbedQuery(text)
	info := &Dense{Model: s.emb.ModelID(), K: rrfK, LexWeight: 1, DenseWeight: 1, Gate: GateRelaxed, EmbedMS: float64(time.Since(start).Microseconds()) / 1000}
	notes, scripts, err := s.denseTop(ctx, w, qv)
	if err != nil {
		return nil, nil, err
	}
	named, err := s.namedProjects(ctx, req.Query, lex)
	if err != nil {
		return nil, nil, err
	}
	dense := notes
	var pick *scriptPick
	if len(notes) == 0 {
		dense = scripts[:min(len(scripts), DensePool)] // kind:script and the like: scripts compete among themselves
	} else {
		pick = pickScript(notes, scripts, lex)
	}
	lex = lex[:min(len(lex), DensePool)]
	info.Lexical, info.Candidates = len(lex), len(dense)
	if slices.ContainsFunc(lex, func(h Hit) bool { return !h.relaxed }) {
		info.Gate = GateStrict
	}
	byRow := make(map[int64]*Hit, len(lex)+len(dense))
	order := make([]int64, 0, len(lex)+len(dense))
	fused := map[int64]float64{}
	for i := range lex {
		byRow[lex[i].rowid] = &lex[i]
		order = append(order, lex[i].rowid)
		fused[lex[i].rowid] += info.LexWeight / float64(rrfK+i+1)
	}
	extra := map[int64]*candidate{}
	for _, d := range dense {
		if _, ok := byRow[d.rowid]; !ok {
			if _, seen := extra[d.rowid]; !seen {
				order = append(order, d.rowid)
				extra[d.rowid] = &candidate{}
			}
		}
	}
	if err := s.hydrateExtra(ctx, extra, w, req, byRow); err != nil {
		return nil, nil, err
	}
	// The dense list is raw cosine, so a superseded near-duplicate ranks
	// beside the current shard. Scale each dense contribution by the status
	// multiplier the lexical score already carries (R-30, found by know's
	// L-012); on the cosine itself it over-demotes drafts.
	for i, d := range dense {
		m := 1.0
		if h, ok := byRow[d.rowid]; ok {
			m = statusOf(h)
		}
		fused[d.rowid] += info.DenseWeight * m / float64(rrfK+i+1)
	}
	order = pick.fuse(info, byRow, fused, order)
	order = info.fuseNamed(named, byRow, fused, order)
	// The scope factor scales the fused score itself: a factor on one list's
	// scores would only move a hit within that list, and reciprocal ranks
	// forget how far (docs/spec/03-search.md §4a).
	for id, h := range byRow {
		if h.scopeMult > 0 {
			fused[id] *= h.scopeMult
		}
	}
	out := assemble(order, len(lex), byRow, fused, dense, req.Explain)
	return out, info, nil
}

// hydrateExtra loads dense-only documents into byRow.
func (s *Searcher) hydrateExtra(ctx context.Context, extra map[int64]*candidate, w *where, req Request, byRow map[int64]*Hit) error {
	if len(extra) == 0 {
		return nil
	}
	hits, err := s.hydrate(ctx, extra, w, req)
	if err != nil {
		return err
	}
	for i := range hits {
		byRow[hits[i].rowid] = &hits[i]
	}
	return nil
}

// assemble orders the fused hits: exact matches first, then fused score,
// then first appearance (lexical order, then dense order). order[:nLex] is
// the lexical list.
func assemble(order []int64, nLex int, byRow map[int64]*Hit, fused map[int64]float64, dense []denseHit, explain bool) []Hit {
	denseRank := make(map[int64]int, len(dense))
	for i, d := range dense {
		denseRank[d.rowid] = i + 1
	}
	pos := make(map[int64]int, len(order))
	out := make([]Hit, 0, len(order))
	best := 0.0
	for i, id := range order {
		pos[id] = i
		h, ok := byRow[id]
		if !ok || h.unfit {
			continue // dropped while hydrating (path globs), or a script that does not fit
		}
		best = max(best, fused[id])
		if explain && h.Explain != nil {
			if i < nLex {
				h.Explain.LexRank = i + 1
			}
			if dr, ok := denseRank[id]; ok {
				h.Explain.DenseRank = dr
				h.Explain.Cosine = round(float64(dense[dr-1].cosine), 4)
			}
			h.Explain.Fused = round(fused[id], 4)
		}
		h.rank = fused[id]
		out = append(out, *h)
	}
	for i := range out {
		if !out[i].Exact && best > 0 {
			out[i].Score = round(fused[out[i].rowid]/best, 2)
		}
	}
	slices.SortStableFunc(out, func(a, b Hit) int {
		return cmp.Or(boolCmp(b.Exact, a.Exact), cmp.Compare(fused[b.rowid], fused[a.rowid]), cmp.Compare(pos[a.rowid], pos[b.rowid]))
	})
	return out
}

// denseTop ranks the documents passing w by cosine with qv (exact search
// over every stored vector of the model): the best DensePool notes, and
// every script apart from them (pickScript chooses among them).
// Equal cosines order by document id: a rowid records when the index saw the
// file, so two indexes of one corpus would rank such documents differently.
func (s *Searcher) denseTop(ctx context.Context, w *where, qv []float32) (notes, scripts []denseHit, err error) {
	q := "SELECT v.doc, d.id, d.path, d.kind, v.vec FROM vectors v JOIN docs d ON d.rowid = v.doc WHERE v.model = ? AND v.dim = ? AND " + w.SQL()
	rows, err := s.db().QueryContext(ctx, q, append([]any{s.emb.ModelID(), len(qv)}, w.args...)...)
	if err != nil {
		return nil, nil, fmt.Errorf("dense search: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var buf []float32
	for rows.Next() {
		var (
			rowid          int64
			id, path, kind string
			blob           []byte
		)
		if err := rows.Scan(&rowid, &id, &path, &kind, &blob); err != nil {
			return nil, nil, fmt.Errorf("dense search: %w", err)
		}
		if !w.matchPath(path) {
			continue
		}
		buf = index.DecodeVector(buf, blob)
		d := denseHit{rowid: rowid, id: id, cosine: embed.Cosine(qv, buf)}
		if kind == string(corpus.Script) {
			scripts = append(scripts, d)
		} else {
			notes = append(notes, d)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("dense search: %w", err)
	}
	byCosine := func(a, b denseHit) int {
		return cmp.Or(cmp.Compare(b.cosine, a.cosine), cmp.Compare(a.id, b.id))
	}
	slices.SortFunc(notes, byCosine)
	slices.SortFunc(scripts, byCosine)
	return notes[:min(len(notes), DensePool)], scripts, nil
}
