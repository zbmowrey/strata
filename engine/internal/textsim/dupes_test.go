package textsim

import (
	"math"
	"strings"
	"testing"
)

const longBody = "Every app instance opens a connection pool with twenty connections and a maintenance thread that never exits"

func corpus() []Doc {
	return []Doc{
		{ID: "pool-size", Title: "The app uses a pool of 20 connections", Body: longBody},
		{ID: "pool-size-2", Title: "The app uses a pool of 20 connection", Body: "short"},
		{ID: "pool-thread", Title: "Unrelated title entirely", Body: longBody + " today"},
		{ID: "aliased", Title: "Something else", Aliases: []string{"Pool-Size-Old"}},
		{ID: "pool-size-old", Title: "Different words here"},
		{ID: "pool-never", Title: "The app never uses a pool of 20 connections"},
		{ID: "reviewed", Title: "Unrelated title entirelyy", Distinct: []string{"pool-thread"}},
	}
}

// TestNegationBodyMatch: a negation mismatch in title or summary drops a
// title match but not a body match (R-58): a verbatim copy under a neutral
// title is still a duplicate, reported on its body alone.
func TestNegationBodyMatch(t *testing.T) {
	t.Parallel()
	docs := []Doc{
		{ID: "no-pool", Title: "The app does not pool connections", Body: longBody},
		{ID: "copy", Title: "The app does pool connections", Body: longBody},
		{ID: "title-only", Title: "The app does pool connection", Body: "short"},
	}
	d := NewDupes(docs)
	got := map[string]Pair{}
	for _, p := range d.Pairs() {
		got[d.Doc(p.A).ID+"+"+d.Doc(p.B).ID] = p
	}
	if p, ok := got["no-pool+copy"]; !ok || p.BodyJaccard < BodyJaccard || p.TitleDice != 0 {
		t.Errorf("body match across a negation mismatch: %+v %v", p, ok)
	}
	if _, ok := got["no-pool+title-only"]; ok {
		t.Error("title-only match across a negation mismatch is a contradiction, not a duplicate")
	}
	if p, ok := got["copy+title-only"]; !ok || p.TitleDice < TitleDice {
		t.Errorf("same-negation title match: %+v %v", p, ok)
	}
	if len(got) != 2 {
		t.Errorf("pairs: %v", got)
	}
	ms := d.Similar(Doc{ID: "new", Title: "The app does not pool connection", Body: longBody})
	var ids []string
	for _, m := range ms {
		ids = append(ids, d.Doc(m.Index).ID)
		if id := d.Doc(m.Index).ID; id != "no-pool" && m.TitleDice != 0 {
			t.Errorf("%s: title score kept across a negation mismatch: %+v", id, m)
		}
	}
	if s := strings.Join(ids, ","); s != "no-pool,copy" {
		t.Errorf("similar: %q", s)
	}
}

func TestPairs(t *testing.T) {
	t.Parallel()
	got := map[string]Pair{}
	d := NewDupes(corpus())
	for _, p := range d.Pairs() {
		got[d.Doc(p.A).ID+"+"+d.Doc(p.B).ID] = p
	}
	if p, ok := got["pool-size+pool-size-2"]; !ok || p.TitleDice < TitleDice || p.BodyJaccard != 0 {
		t.Errorf("title pair: %+v %v", p, ok)
	}
	if p, ok := got["pool-size+pool-thread"]; !ok || p.BodyJaccard < BodyJaccard || p.TitleDice != 0 {
		t.Errorf("body pair: %+v %v", p, ok)
	}
	if p, ok := got["aliased+pool-size-old"]; !ok || p.TitleDice != 1 {
		t.Errorf("alias pair: %+v %v", p, ok)
	}
	for _, k := range []string{"pool-size+pool-never", "pool-thread+reviewed"} {
		if _, ok := got[k]; ok {
			t.Errorf("%s: negated twins and distinct_from pairs are not duplicates", k)
		}
	}
	if len(got) != 3 {
		t.Errorf("pairs: %v", got)
	}
}

func TestSimilar(t *testing.T) {
	t.Parallel()
	d := NewDupes(corpus())
	ids := func(ms []Match) string {
		var s []string
		for _, m := range ms {
			s = append(s, d.Doc(m.Index).ID)
		}
		return strings.Join(s, ",")
	}
	cases := []struct {
		q    Doc
		want string
	}{
		{Doc{ID: "pool-size", Title: "The app uses a pool of 20 connections", Body: longBody}, "pool-size-2,pool-thread"}, // itself excluded
		{Doc{ID: "new-one", Title: "The app uses a pool of 20 connections!"}, "pool-size,pool-size-2"},
		{Doc{ID: "new-one", Title: "x", Body: longBody}, "pool-size,pool-thread"},
		{Doc{ID: "new-one", Title: "x", Body: longBody, Distinct: []string{"pool-size"}}, "pool-thread"},
		{Doc{ID: "pool-size-old", Title: "x"}, "aliased"},                         // id is another's alias
		{Doc{ID: "new-one", Title: "x", Aliases: []string{"Aliased"}}, "aliased"}, // alias is another's id
		{Doc{ID: "new-one", Title: "The app never uses a pool of 20 connection"}, "pool-never"},
		{Doc{ID: "new-one", Title: "Nothing alike at all"}, ""},
	}
	for _, c := range cases {
		if got := ids(d.Similar(c.q)); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.q, got, c.want)
		}
	}
}

func TestNegated(t *testing.T) {
	t.Parallel()
	for s, want := range map[string]bool{"Never reuse it": true, "Don't, ever.": true, "Reuse it": false, "knot": false} {
		if Negated(s) != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
}

// unit returns a unit vector at the given angle (radians) in the plane.
func unit(angle float64) []float32 {
	return []float32{float32(math.Cos(angle)), float32(math.Sin(angle)), 0}
}

func denseCorpus() []Doc {
	return []Doc{
		{ID: "pool-limit", Title: "Each service holds twenty database connections", Vec: unit(0)},
		{ID: "pool-cap", Title: "Connection pools are capped per process", Vec: unit(0.2)},    // cosine 0.98 with pool-limit
		{ID: "pool-never", Title: "Services never pool database connections", Vec: unit(0.1)}, // negated twin
		{ID: "reviewed", Title: "Pool sizing was reviewed", Vec: unit(0.1), Distinct: []string{"pool-limit", "pool-cap"}},
		{ID: "far", Title: "Kubernetes probes", Vec: unit(1.2)},
		{ID: "no-vector", Title: "Something with no embedding"},
		{ID: "other-model", Title: "A vector of another size", Vec: []float32{1, 0}},
	}
}

func TestDensePairs(t *testing.T) {
	t.Parallel()
	if got := NewDupes(denseCorpus()).Pairs(); len(got) != 0 {
		t.Fatalf("without WithDense the corpus has no duplicates: %+v", got)
	}
	d := NewDupes(denseCorpus()).WithDense(0.9)
	got := d.Pairs()
	if len(got) != 1 || d.Doc(got[0].A).ID != "pool-limit" || d.Doc(got[0].B).ID != "pool-cap" {
		t.Fatalf("dense pairs (negation, distinct_from, missing and mismatched vectors excluded): %+v", got)
	}
	if p := got[0]; p.Lexical() || math.Abs(p.Cosine-math.Cos(0.2)) > 1e-4 {
		t.Errorf("dense-only pair: %+v", p)
	}
	// The threshold decides: above the pair's cosine nothing matches, 0 is off.
	if got := NewDupes(denseCorpus()).WithDense(0.99).Pairs(); len(got) != 0 {
		t.Errorf("threshold 0.99: %+v", got)
	}
	if got := NewDupes(denseCorpus()).WithDense(0).Pairs(); len(got) != 0 {
		t.Errorf("threshold 0: %+v", got)
	}
	// A lexical pair keeps its lexical scores and gains the cosine.
	docs := corpus()
	docs[0].Vec, docs[1].Vec = unit(0), unit(0.1)
	for _, p := range NewDupes(docs).WithDense(0.9).Pairs() {
		if p.A == 0 && p.B == 1 && (!p.Lexical() || p.Cosine < 0.99) {
			t.Errorf("lexical+dense pair: %+v", p)
		}
	}
}

func TestDenseSimilar(t *testing.T) {
	t.Parallel()
	d := NewDupes(denseCorpus()).WithDense(0.9)
	q := Doc{ID: "new-shard", Title: "How many connections a worker opens", Vec: unit(0.05)}
	got := d.Similar(q)
	if len(got) != 3 || d.Doc(got[0].Index).ID != "pool-limit" || d.Doc(got[1].Index).ID != "pool-cap" || d.Doc(got[2].Index).ID != "reviewed" {
		t.Fatalf("similar: %+v", got)
	}
	if got[0].Lexical() || got[0].Cosine < 0.99 {
		t.Errorf("match: %+v", got[0])
	}
	q.Distinct = []string{"pool-limit", "reviewed"}
	if got = d.Similar(q); len(got) != 1 || d.Doc(got[0].Index).ID != "pool-cap" {
		t.Errorf("distinct_from on the query: %+v", got)
	}
	q.Vec = nil
	if got = d.Similar(q); len(got) != 0 {
		t.Errorf("no query vector: %+v", got)
	}
	// A document is never its own duplicate.
	if got = d.Similar(d.Doc(4)); len(got) != 0 {
		t.Errorf("self: %+v", got)
	}
}
