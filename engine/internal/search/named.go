package search

import (
	"context"
	"fmt"
	"slices"

	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/index"
)

// namedPool is how many records of the projects a query names are fused as a
// list of their own. Project records have no vectors, so in a fused search
// they can never earn the dense list's contribution, and shards that have one
// push them out of the listing (know L-187: the right record was in the top
// 20 for 0 of 40 questions). Three was as good as no cap at a listing of 5
// and leaves the rest of a longer listing to shards (know L-190).
const namedPool = 3

// projectWord next to a slug that also names something else (named) makes it
// name the project.
const projectWord = "project"

// namedProjects returns the first namedPool records in lex, which is in
// lexical order, that belong to a project the query names.
func (s *Searcher) namedProjects(ctx context.Context, q Query, lex []Hit) ([]Hit, error) {
	toks := queryTokens(q)
	dir := s.ix.Instance().Config.Paths.Projects
	named := map[string]bool{}
	var out []Hit
	for i := range lex {
		if lex[i].Kind != string(corpus.Project) {
			continue
		}
		slug := index.ProjectSlug(lex[i].Path, dir)
		is, seen := named[slug]
		if !seen {
			var err error
			if is, err = s.namesProject(ctx, toks, slug); err != nil {
				return nil, err
			}
			named[slug] = is
		}
		if !is {
			continue
		}
		if out = append(out, lex[i]); len(out) == namedPool {
			break
		}
	}
	return out, nil
}

// namesProject reports whether the query tokens name the project with this
// slug: its words as consecutive tokens. A slug that is also the name of
// something else counts only beside the word "project": a one-word slug
// ("tube", "k8s"), or the id of a document that is not a project record
// ("hockey-pool"). Those are mostly apps that shards describe, and lifting
// their project records pushes the shards out (know L-190).
func (s *Searcher) namesProject(ctx context.Context, toks []string, slug string) (bool, error) {
	words := scopeTokens(slug)
	if len(words) == 0 || !containsSeq(toks, words) {
		return false, nil
	}
	if containsSeq(toks, append(slices.Clone(words), projectWord)) || containsSeq(toks, append([]string{projectWord}, words...)) {
		return true, nil
	}
	if len(words) == 1 {
		return false, nil
	}
	shared, err := s.otherDocHasID(ctx, slug)
	return !shared, err
}

// otherDocHasID reports whether a document that is not a project record has
// this id, so that the id alone names that document (a shard wins the bare id,
// and the project is listed as project:<slug>).
func (s *Searcher) otherDocHasID(ctx context.Context, id string) (bool, error) {
	var n int
	if err := s.db().QueryRowContext(ctx, "SELECT count(*) FROM docs WHERE id = ? AND kind <> ?", id, string(corpus.Project)).Scan(&n); err != nil {
		return false, fmt.Errorf("search named project: %w", err)
	}
	return n > 0, nil
}

// fuseNamed adds the named projects' records to the fused scores as a list
// with the dense list's weight (term), hydrating byRow for those below the lexical
// pool. It returns order with those records appended.
func fuseNamed(named []Hit, term func(i int, m float64) float64, byRow map[int64]*Hit, fused map[int64]float64, order []int64) []int64 {
	for i := range named {
		id := named[i].rowid
		if _, ok := byRow[id]; !ok {
			byRow[id] = &named[i]
			order = append(order, id)
		}
		h := byRow[id]
		if h.Explain != nil {
			h.Explain.ProjectRank = i + 1
		}
		fused[id] += term(i, statusOf(h))
	}
	return order
}
