package search

import "testing"

func TestWithTagFTS(t *testing.T) {
	t.Parallel()
	q, err := Parse("tag:billing -tag:old stores data")
	if err != nil {
		t.Fatal(err)
	}
	got := withTagFTS(`("stores") AND ("data")`, q)
	want := `(("stores") AND ("data")) AND (tags : "billing")`
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
	if got := withTagFTS(`("x")`, Query{}); got != `("x")` {
		t.Fatalf("no tag filter should leave expr unchanged: %s", got)
	}
}
