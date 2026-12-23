package search

import (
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

// projectWord next to a one-word slug makes it name the project.
const projectWord = "project"

// namedProjects returns the first namedPool records in lex, which is in
// lexical order, that belong to a project the query names.
func (s *Searcher) namedProjects(q Query, lex []Hit) []Hit {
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
			is = namesProject(toks, scopeTokens(slug))
			named[slug] = is
		}
		if !is {
			continue
		}
		if out = append(out, lex[i]); len(out) == namedPool {
			break
		}
	}
	return out
}

// namesProject reports whether the query tokens name the project with this
// slug: a slug of several words as consecutive tokens, a one-word slug only
// beside the word "project". One-word slugs are often also the name of an app
// that shards describe ("tube", "k8s"); lifting project records for those
// lost nDCG@10 0.008 on know's gate suite (L-190).
func namesProject(toks, slug []string) bool {
	switch len(slug) {
	case 0:
		return false
	case 1:
		return containsSeq(toks, []string{slug[0], projectWord}) || containsSeq(toks, []string{projectWord, slug[0]})
	default:
		return containsSeq(toks, slug)
	}
}

// fuseNamed adds the named projects' records to the fused scores as a list
// with the dense list's weight, hydrating byRow for those below the lexical
// pool. It returns order with those records appended.
func (d *Dense) fuseNamed(named []Hit, byRow map[int64]*Hit, fused map[int64]float64, order []int64) []int64 {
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
		fused[id] += d.DenseWeight * statusOf(h) / float64(d.K+i+1)
	}
	return order
}
