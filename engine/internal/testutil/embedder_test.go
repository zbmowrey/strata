package testutil

import (
	"math"
	"testing"
)

func TestFakeEmbedder(t *testing.T) {
	t.Parallel()
	f := &FakeEmbedder{}
	dot := func(a, b []float32) float64 {
		var s float64
		for i := range a {
			s += float64(a[i]) * float64(b[i])
		}
		return s
	}
	undo, rollback, cache := f.EmbedQuery("undo the ship"), f.Embed("Rollback a deploy"), f.Embed("cache keys")
	if dot(undo, rollback) < 0.9 || dot(undo, cache) > 0.1 {
		t.Fatalf("concepts: %.2f %.2f", dot(undo, rollback), dot(undo, cache))
	}
	if n := dot(cache, cache); math.Abs(n-1) > 1e-5 {
		t.Fatalf("norm %f", n)
	}
	if v := f.Embed(""); dot(v, v) != 0 {
		t.Fatal("empty text")
	}
	if f.ModelID() != "fake" || (&FakeEmbedder{Model: "m"}).ModelID() != "m" || f.Close() != nil || f.Calls.Load() != 4 {
		t.Fatal("identity")
	}
}
