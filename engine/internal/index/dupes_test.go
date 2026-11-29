package index

import (
	"slices"
	"testing"
)

func TestLiveShardAndDupDoc(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		r    Record
		want bool
	}{
		{Record{Kind: "shard", Status: "active"}, true},
		{Record{Kind: "shard"}, true},
		{Record{Kind: "shard", Status: "draft"}, true},
		{Record{Kind: "shard", Status: "superseded"}, false},
		{Record{Kind: "shard", Status: "active", Private: true}, false},
		{Record{Kind: "inbox"}, false},
	} {
		if got := c.r.LiveShard(); got != c.want {
			t.Errorf("%+v: %v", c.r, got)
		}
	}
	r := Record{ID: "a", Title: "<!-- fill: title -->", Body: "Body.", Aliases: []string{"b"}, Meta: map[string]any{"distinct_from": []any{"c", 7, ""}}}
	d := r.DupDoc()
	if d.ID != "a" || d.Title != "" || d.Body != "Body." || !slices.Equal(d.Aliases, []string{"b"}) || !slices.Equal(d.Distinct, []string{"c", "7"}) {
		t.Fatalf("%+v", d)
	}
}
