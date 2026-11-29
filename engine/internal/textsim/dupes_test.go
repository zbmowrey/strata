package textsim

import (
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
