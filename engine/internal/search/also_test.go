package search

import (
	"reflect"
	"testing"
)

func hitsOf(ids ...string) []Hit {
	hs := make([]Hit, 0, len(ids))
	for _, id := range ids {
		hs = append(hs, Hit{ID: id})
	}
	return hs
}

func idsOf(r *Result) []string {
	ids := make([]string, 0, len(r.Hits))
	for _, h := range r.Hits {
		ids = append(ids, h.ID)
	}
	return ids
}

func TestInterleave(t *testing.T) {
	t.Parallel()
	a := &Result{Query: "q", Hits: hitsOf("a", "b", "c"), Total: 7, MS: 2, Stale: 1, Dense: &Dense{K: 5}}
	b := &Result{Query: "r1", Hits: hitsOf("b", "d"), Total: 2, MS: 3}
	c := &Result{Query: "r2", Hits: hitsOf("e", "a", "f", "g"), Total: 4, MS: 1, Stale: 2}
	got := Interleave([]*Result{a, b, c}, []string{"q", "r1", "r2"}, 5)
	if want := []string{"a", "b", "e", "d", "c"}; !reflect.DeepEqual(idsOf(got), want) {
		t.Fatalf("ids = %v, want %v", idsOf(got), want)
	}
	if got.Hits[1].Via != "r1" || got.Hits[2].Via != "r2" || got.Hits[3].Via != "r1" {
		t.Fatalf("via: %+v", got.Hits)
	}
	if got.Total != 7 || got.MS != 6 || got.Stale != 2 || got.Query != "q" || got.Dense == nil {
		t.Fatalf("merged: %+v", got)
	}
	if !reflect.DeepEqual(got.Also, []string{"r1", "r2"}) {
		t.Fatalf("also = %v", got.Also)
	}
	all := Interleave([]*Result{a, b, c}, []string{"q", "r1", "r2"}, 0)
	if len(all.Hits) != 7 {
		t.Fatalf("no limit: %v", idsOf(all))
	}
}

func TestInterleaveEmpty(t *testing.T) {
	t.Parallel()
	if r := Interleave(nil, nil, 5); len(r.Hits) != 0 {
		t.Fatal("empty input")
	}
	a := &Result{Query: "q", Suggestions: []string{"try x"}}
	b := &Result{Query: "r"}
	got := Interleave([]*Result{a, b}, []string{"q", "r"}, 5)
	if len(got.Hits) != 0 || !reflect.DeepEqual(got.Suggestions, []string{"try x"}) {
		t.Fatalf("got %+v", got)
	}
	b.Hits = hitsOf("z")
	if got := Interleave([]*Result{a, b}, []string{"q", "r"}, 5); got.Suggestions != nil || got.Total != 1 {
		t.Fatalf("suggestions kept with hits: %+v", got)
	}
}
