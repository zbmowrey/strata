package search

import (
	"context"
	"fmt"
	"strings"
)

// relaxDiscount scales candidates that match only some of the query's
// terms (docs/spec/03-search.md §4 step 3a).
const relaxDiscount = 0.6

// relaxFloor drops relaxed candidates far below the best relaxed match
// (they typically share one common word with the query).
const relaxFloor = 0.3

// stopwords are dropped from the relaxed query: they match almost every
// document and say nothing about the topic.
var stopwords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true, "by": true, "can": true,
	"do": true, "does": true, "for": true, "from": true, "how": true, "i": true, "if": true, "in": true, "is": true,
	"it": true, "me": true, "my": true, "of": true, "on": true, "or": true, "should": true, "so": true, "the": true,
	"this": true, "to": true, "we": true, "what": true, "when": true, "where": true, "which": true, "who": true,
	"why": true, "with": true, "you": true, "our": true, "after": true, "before": true, "there": true, "than": true,
}

// relaxedExpr ORs the query's positive term groups (stopwords dropped). It
// is empty when fewer than two meaningful groups remain: a one-term query
// has nothing to relax.
func relaxedExpr(q Query, syn Synonyms) string {
	var parts []string
	for _, g := range q.Groups {
		if g.Neg {
			continue
		}
		if alts := relaxedAlts(g, syn); len(alts) > 0 {
			parts = append(parts, strings.Join(alts, " OR "))
		}
	}
	if len(parts) < 2 {
		return ""
	}
	return strings.Join(parts, " OR ")
}

// relaxedAlts returns a group's FTS terms (with synonyms), minus stopwords.
func relaxedAlts(g Group, syn Synonyms) []string {
	var alts []string
	for _, t := range g.Alts {
		if !t.Phrase && stopwords[strings.ToLower(t.Text)] {
			continue
		}
		ft := ftsTerm(t)
		if ft == "" {
			continue
		}
		alts = append(alts, ft)
		if t.Phrase || t.Prefix {
			continue
		}
		for _, alt := range syn[strings.ToLower(t.Text)] {
			alts = append(alts, ftsTerm(Term{Text: alt}))
		}
	}
	return alts
}

// relaxGateMinDF is the smallest df limit at which the rare-term gate engages.
const relaxGateMinDF = 50

// relax adds documents matching any meaningful query term when the strict
// (all-terms) query found fewer than the limit. BM25 still rewards matching
// more terms; relaxed candidates are discounted below strict ones.
func (s *Searcher) relax(ctx context.Context, req Request, w *where, cands map[int64]*candidate) error {
	expr := relaxedExpr(req.Query, req.Synonyms)
	if s.cfg.RelaxGateDF > 0 && expr != "" {
		gated, err := s.gateRare(ctx, req.Query, req.Synonyms, expr)
		if err != nil {
			return err
		}
		expr = gated
	}
	if expr == "" {
		return nil
	}
	loose := map[int64]*candidate{}
	if s.cfg.SkipCounts {
		// The relaxed total is never used; skip counting every OR match.
		q, _, args := lexicalSQL(expr, w, s.weights())
		if err := s.scoreInto(ctx, q, args, loose); err != nil {
			return err
		}
	} else if _, err := s.lexical(ctx, expr, w, loose); err != nil {
		return err
	}
	for id, c := range loose {
		if _, strict := cands[id]; !strict && c.norm >= relaxFloor {
			c.relaxed = true
			cands[id] = c
		}
	}
	return nil
}

// gateRare restricts the any-term query to documents containing at least one
// rare term (df ≤ RelaxGateDF of all documents) while keeping every term in
// the expression, so bm25 still scores the common ones: (rare…) AND (all…).
// With no rare term the expression is unchanged (R-16 O4). The gate engages
// only when its df limit reaches relaxGateMinDF documents: on a small corpus
// a fractional limit of one or two documents would drop nearly every relaxed
// candidate (know measured answer success 0.97 -> 0.45 at ~100 docs), and the
// fallback is cheap there anyway.
func (s *Searcher) gateRare(ctx context.Context, q Query, syn Synonyms, full string) (string, error) {
	var n int
	if err := s.db().QueryRowContext(ctx, "SELECT count(*) FROM docs").Scan(&n); err != nil {
		return full, fmt.Errorf("search relax: %w", err)
	}
	limit := int(s.cfg.RelaxGateDF * float64(n))
	minDF := relaxGateMinDF
	if s.gateMinDF > 0 {
		minDF = s.gateMinDF
	}
	if limit < minDF {
		return full, nil
	}
	var rare []string
	for _, g := range q.Groups {
		if g.Neg {
			continue
		}
		for _, alt := range relaxedAlts(g, syn) {
			var c int
			if err := s.db().QueryRowContext(ctx, "SELECT count(*) FROM (SELECT 1 FROM docs_fts WHERE docs_fts MATCH ? LIMIT ?)", alt, limit+1).Scan(&c); err != nil {
				return full, fmt.Errorf("search relax df: %w", err)
			}
			if c <= limit {
				rare = append(rare, alt)
			}
		}
	}
	if len(rare) == 0 {
		return full, nil
	}
	return "(" + strings.Join(rare, " OR ") + ") AND (" + full + ")", nil
}
