package graph

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/schema"
)

// The ranking know R-33 measured (docs/spec/03-search.md §6.3).
const (
	suggestDepth = 5000 // pairs kept from each list
	suggestK     = 60   // reciprocal-rank-fusion constant
)

// Suggestion is an unlinked pair of notes that should probably be linked.
type Suggestion struct {
	A      string  `json:"a"`
	ATitle string  `json:"a_title"`
	B      string  `json:"b"`
	BTitle string  `json:"b_title"`
	Score  float64 `json:"score"`
}

// pair is two note indexes, a < b.
type pair struct{ a, b int }

type scoredPair struct {
	pair
	score float64
}

// Suggest ranks the unlinked pairs of live public shards by the fusion of
// Adamic-Adar over links and tags with the cosine of vecs (by shard id), and
// skips siblings and pairs either note lists in link_declined. noVec counts the shards that vecs lacks. limit 0 means all.
func (g *Graph) Suggest(ctx context.Context, vecs map[string][]float32, limit int) (out []Suggestion, noVec int, err error) {
	var ids, titles []string
	var unit [][]float64
	index := map[string]int{}
	err = g.each(ctx, `SELECT id, title, '' FROM docs WHERE kind = 'shard' AND private = 0
		AND coalesce(status, '') IN ('', 'active', 'draft') ORDER BY id`, func(id, title, _ string) {
		index[id] = len(ids)
		ids, titles, unit = append(ids, id), append(titles, title), append(unit, normalize(vecs[id]))
		if unit[index[id]] == nil {
			noVec++
		}
	})
	if err != nil {
		return nil, 0, err
	}
	nbr, linked, err := g.neighbors(ctx, index)
	if err != nil {
		return nil, 0, err
	}
	declined, err := g.declined(ctx, index)
	if err != nil {
		return nil, 0, err
	}
	for _, p := range fuse(best(len(ids), 1e9, linked, adamicAdar(nbr)), best(len(ids), 1e6, linked, cosine(unit))) {
		if declined[p.pair] || sibling(ids[p.a], ids[p.b]) { // after ranking: the other scores do not move
			continue
		}
		out = append(out, Suggestion{A: ids[p.a], ATitle: titles[p.a], B: ids[p.b], BTitle: titles[p.b], Score: roundTo(p.score, 1e6)})
		if limit > 0 && len(out) == limit {
			break
		}
	}
	return out, noVec, nil
}

// neighbors returns each node's neighbors, sorted, and the pairs joined by a
// link of any kind. Nodes are the notes of index, then one node per tag. Only
// wikilinks (the one link shards make in their text) and tags make neighbors.
func (g *Graph) neighbors(ctx context.Context, index map[string]int) (nbr [][]int, linked map[pair]bool, err error) {
	nbr = slices.Repeat([][]int{nil}, len(index))
	join := func(a, b int) { nbr[a], nbr[b] = append(nbr[a], b), append(nbr[b], a) }
	linked = map[pair]bool{}
	err = g.each(ctx, `SELECT DISTINCT s.id, coalesce(t.id, a.id, ''), l.kind
		FROM (SELECT src, dst_id, kind FROM links UNION ALL SELECT src, dst_id, 'departs_from' FROM departures) l JOIN docs s ON s.rowid = l.src
		LEFT JOIN docs t ON t.id = l.dst_id
		LEFT JOIN docs a ON a.rowid = (SELECT doc FROM alias_owner WHERE alias = lower(l.dst_id))`, func(src, dst, kind string) {
		i, okSrc := index[src]
		j, okDst := index[dst]
		if !okSrc || !okDst || i == j {
			return
		}
		linked[pair{min(i, j), max(i, j)}] = true
		if kind == "wikilink" {
			join(i, j)
		}
	})
	if err != nil {
		return nil, nil, err
	}
	tags := map[string]int{}
	err = g.each(ctx, "SELECT DISTINCT d.id, t.tag, '' FROM tags t JOIN docs d ON d.rowid = t.doc ORDER BY t.tag, d.id", func(id, tag, _ string) {
		i, ok := index[id]
		if !ok {
			return
		}
		if _, ok := tags[tag]; !ok {
			tags[tag] = len(nbr)
			nbr = append(nbr, nil)
		}
		join(i, tags[tag])
	})
	if err != nil {
		return nil, nil, err
	}
	for i, ns := range nbr {
		slices.Sort(ns) // float sums must not depend on row order
		nbr[i] = slices.Compact(ns)
	}
	return nbr, linked, nil
}

// declined returns the pairs of index that either note turned down in
// link_declined, by id or by an alias of the other note.
func (g *Graph) declined(ctx context.Context, index map[string]int) (map[pair]bool, error) {
	out := map[pair]bool{}
	err := g.each(ctx, `SELECT s.id, coalesce(t.id, a.id, ''), '' FROM docs s JOIN json_each(s.meta_json, '$.`+schema.KeyLinkDeclined+`') l
		LEFT JOIN docs t ON t.id = l.value
		LEFT JOIN docs a ON a.rowid = (SELECT doc FROM alias_owner WHERE alias = lower(l.value))
		WHERE s.kind = 'shard'`, func(src, dst, _ string) {
		i, okSrc := index[src]
		j, okDst := index[dst]
		if okSrc && okDst {
			out[pair{min(i, j), max(i, j)}] = true
		}
	})
	return out, err
}

// each calls fn with each row of a query that selects three strings.
func (g *Graph) each(ctx context.Context, q string, fn func(a, b, c string)) error {
	rows, err := g.db.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("graph suggest: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var a, b, c string
		if err := rows.Scan(&a, &b, &c); err != nil {
			return fmt.Errorf("graph suggest: %w", err)
		}
		fn(a, b, c)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("graph suggest: %w", err)
	}
	return nil
}

// adamicAdar scores i with each later note by the sum, over shared neighbors
// z, of 1/ln(neighbors of z).
func adamicAdar(nbr [][]int) func(i int, row []float64) {
	return func(i int, row []float64) {
		for _, z := range nbr[i] {
			w := 1 / math.Log(float64(len(nbr[z]))) // only used when z has a second neighbor
			for _, j := range nbr[z] {
				if j > i && j < len(row) {
					row[j] += w
				}
			}
		}
	}
}

// cosine scores i with each later note by the dot product of unit vectors.
func cosine(unit [][]float64) func(i int, row []float64) {
	return func(i int, row []float64) {
		for j := i + 1; j < len(row); j++ {
			u, v, sum := unit[i], unit[j], 0.0
			if len(u) == len(v) {
				for k, x := range u {
					sum += x * v[k]
				}
			}
			row[j] = sum
		}
	}
}

// best lists the suggestDepth unlinked pairs of n notes that score highest,
// in bounded memory. Scores are rounded to 1/unit so that float noise cannot
// order a tie; only positive ones count.
func best(n int, unit float64, linked map[pair]bool, score func(i int, row []float64)) []scoredPair {
	var out []scoredPair
	row := make([]float64, n)
	for i := range n {
		clear(row)
		score(i, row)
		for j := i + 1; j < n; j++ {
			if s := roundTo(row[j], unit); s > 0 && !linked[pair{i, j}] {
				out = append(out, scoredPair{pair{i, j}, s})
			}
		}
		if len(out) > 8*suggestDepth {
			sortPairs(out)
			out = out[:suggestDepth]
		}
	}
	sortPairs(out)
	return out[:min(len(out), suggestDepth)]
}

// normalize returns v at unit length, or nil when it has no direction.
func normalize(v []float32) []float64 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return nil
	}
	out := make([]float64, len(v))
	for i, x := range v {
		out[i] = float64(x) / math.Sqrt(sum)
	}
	return out
}

// fuse joins ranked lists by reciprocal rank.
func fuse(lists ...[]scoredPair) []scoredPair {
	sum := map[pair]float64{}
	for _, l := range lists {
		for r, p := range l {
			sum[p.pair] += 1 / float64(suggestK+r+1)
		}
	}
	out := make([]scoredPair, 0, len(sum))
	for p, s := range sum {
		out = append(out, scoredPair{p, roundTo(s, 1e12)})
	}
	sortPairs(out)
	return out
}

// sortPairs orders by score (highest first), then by the two ids.
func sortPairs(ps []scoredPair) {
	slices.SortFunc(ps, func(x, y scoredPair) int {
		return cmp.Or(cmp.Compare(y.score, x.score), cmp.Compare(x.a, y.a), cmp.Compare(x.b, y.b))
	})
}

// sibling reports whether two ids are equal once one or two leading words are
// dropped from each: one subject treated for two languages or apps.
func sibling(a, b string) bool {
	x, y := strings.Split(a, "-"), strings.Split(b, "-")
	for i := 1; i <= 2 && i < len(x); i++ {
		for j := 1; j <= 2 && j < len(y); j++ {
			if slices.Equal(x[i:], y[j:]) {
				return true
			}
		}
	}
	return false
}

func roundTo(f, unit float64) float64 { return math.Round(f*unit) / unit }
