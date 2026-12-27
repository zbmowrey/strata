package search

import (
	"slices"
	"testing"
)

func TestPickScript(t *testing.T) {
	t.Parallel()
	notes := []denseHit{{rowid: 1, cosine: 0.70}, {rowid: 2, cosine: 0.64}}
	lex := func(bm25 float64) []Hit {
		return []Hit{
			{rowid: 1, Kind: "shard", bm25: -20, relaxed: true},
			{rowid: 10, Kind: "script", bm25: bm25, relaxed: true},
		}
	}
	for name, c := range map[string]struct {
		cosine float32
		bm25   float64
		rank   int // 0 = not picked
	}{
		"fits":               {0.65, -12, 2},
		"best of all":        {0.80, -12, 1},
		"too far in meaning": {0.60, -12, 0},
		"behind the note":    {0.615, -12, 0},
		"few of the words":   {0.65, -7, 0},
	} {
		hits := lex(c.bm25)
		p := pickScript(notes, []denseHit{{rowid: 10, cosine: c.cosine}}, hits)
		if (p != nil) != (c.rank > 0) || hits[1].unfit != (p == nil) {
			t.Errorf("%s: pick %+v, unfit %v", name, p, hits[1].unfit)
			continue
		}
		if p != nil && p.rank != c.rank {
			t.Errorf("%s: rank %d, want %d", name, p.rank, c.rank)
		}
	}
	// A script holding every word of the query stays, fit or not, and so does
	// one without a vector: nothing was measured.
	hits := lex(-12)
	hits[1].relaxed = false
	if p := pickScript(notes, []denseHit{{rowid: 10, cosine: 0.3}}, hits); p != nil || hits[1].unfit {
		t.Errorf("all words: %+v unfit %v", p, hits[1].unfit)
	}
	hits = lex(-12)
	if p := pickScript(notes, nil, hits); p != nil || hits[1].unfit {
		t.Errorf("no vector: %+v unfit %v", p, hits[1].unfit)
	}
}

func TestPickScriptPrefersBothRanks(t *testing.T) {
	t.Parallel()
	notes := []denseHit{{rowid: 1, cosine: 0.70}}
	lex := []Hit{
		{rowid: 10, Kind: "script", ID: "words", bm25: -20, relaxed: true},
		{rowid: 11, Kind: "script", ID: "both", bm25: -18, relaxed: true},
		{rowid: 12, Kind: "script", ID: "old", bm25: -17, relaxed: true, Status: "deprecated"},
	}
	scripts := []denseHit{{rowid: 12, cosine: 0.75}, {rowid: 11, cosine: 0.72}, {rowid: 13, cosine: 0.71}, {rowid: 10, cosine: 0.63}}
	if p := pickScript(notes, scripts, lex); p == nil || p.hit.ID != "both" {
		t.Fatalf("pick %+v", p)
	}
}

func TestCutListingAddsTheScript(t *testing.T) {
	t.Parallel()
	list := func(at, n int) []Hit {
		out := hitsOf("a", "b", "c", "d", "e", "f", "g", "h")[:n]
		if at < 0 {
			return out
		}
		return slices.Insert(out, at, Hit{ID: "S", reserved: true})
	}
	for _, c := range []struct {
		at, n, limit int
		want         []string
	}{
		{-1, 8, 3, []string{"a", "b", "c"}},
		{8, 8, 5, []string{"a", "b", "c", "d", "S", "e"}},
		{6, 8, 8, []string{"a", "b", "c", "d", "S", "e", "f", "g", "h"}},
		{1, 8, 3, []string{"a", "S", "b", "c"}},
		{7, 8, 2, []string{"a", "b", "S"}},
		{1, 1, 5, []string{"a", "S"}},
	} {
		if got := ids(cutListing(list(c.at, c.n), c.limit)); !slices.Equal(got, c.want) {
			t.Errorf("at %d of %d, limit %d: %v, want %v", c.at, c.n, c.limit, got, c.want)
		}
	}
}

// The script that fits is listed within the first five rows, and the notes
// keep the rows and the order they have without it.
func TestScriptJoinsTheListing(t *testing.T) {
	t.Parallel()
	s := denseFixture(t)
	const q = "which migration has no downgrade before the database release"
	res := query(t, s, q, 5)
	at := slices.IndexFunc(res.Hits, func(h Hit) bool { return h.ID == "check-migrations" })
	if at < 0 || at >= scriptRow || len(res.Hits) != 6 {
		t.Fatalf("script at %d of %v", at, ids(res.Hits))
	}
	notes := query(t, s, q+" kind:shard kind:inbox kind:playbook kind:hub kind:project kind:question", 5)
	if got := slices.Delete(slices.Clone(res.Hits), at, at+1); !slices.Equal(ids(got), ids(notes.Hits)) {
		t.Fatalf("notes moved: %v, without scripts %v", ids(got), ids(notes.Hits))
	}
	// Asked for by kind, scripts are ranked among themselves within the limit.
	only := query(t, s, q+" kind:script", 2)
	if len(only.Hits) > 2 || only.Hits[0].ID != "check-migrations" || only.Dense.Candidates == 0 {
		t.Fatalf("kind:script: %v %+v", ids(only.Hits), only.Dense)
	}
}

func TestNoScriptWhenNoneFits(t *testing.T) {
	t.Parallel()
	s := denseFixture(t)
	for _, q := range []string{"paint the garden fence green", "kubernetes pod probe values", "undo previous"} {
		for _, h := range query(t, s, q, 10).Hits {
			if h.Kind == "script" {
				t.Errorf("%q lists %s", q, h.ID)
			}
		}
	}
}
