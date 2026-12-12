package search

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/srcref"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func driftDoc(id, sources string) string {
	return "---\nid: " + id + "\ntitle: Zebrafish probe " + id + "\nsummary: Zebrafish drift probe.\ntype: fact\ntags: [garden]\nstatus: active\ntrust: observed\ncreated: 2026-10-01\nupdated: 2026-10-01\nsources:\n" + sources + "---\nZebrafish body.\n"
}

// TestDriftMarker: a listed or shown shard is marked when a hashed source's
// file content differs; a touch does not mark it, unhashed sources never
// do, the order and scores are untouched, and drift_check = false is off.
func TestDriftMarker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := testutil.CopyFixture(t, "instance-basic")
	cited := testutil.WriteFile(t, dir, "notes/a.yaml", "replicas: 2\n")
	h := srcref.HashBytes([]byte("replicas: 2\n"))
	k := "knowledge/infra/drift/"
	testutil.WriteFile(t, dir, k+"zebra-hashed.md", driftDoc("zebra-hashed",
		"  - { kind: file, ref: \"notes/a.yaml (replicas)\", at: 2026-10-01, hash: \""+h+"\" }\n  - { kind: file, ref: notes/gone.yaml, at: 2026-10-01, hash: \""+h+"\" }\n"))
	testutil.WriteFile(t, dir, k+"zebra-dated.md", driftDoc("zebra-dated", "  - { kind: file, ref: notes/a.yaml, at: 2026-10-01 }\n"))
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ix, _, err := index.Open(ctx, inst, index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	s := New(ix)
	marks := func() (map[string][]string, []string, []float64) {
		res := query(t, s, "zebrafish", 5)
		out := map[string][]string{}
		var scores []float64
		for _, hit := range res.Hits {
			scores = append(scores, hit.Score)
			if hit.Drifted {
				out[hit.ID] = hit.DriftedSources
			}
		}
		return out, ids(res.Hits), scores
	}
	clean, order, scores := marks()
	if len(clean) != 0 || len(order) != 2 {
		t.Fatalf("matching hash should not mark: %v %v", clean, order)
	}
	// Touched: new mtime, same bytes.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(cited, later, later); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := marks(); len(got) != 0 {
		t.Fatalf("a touch should not mark: %v", got)
	}
	// Edited the same day.
	testutil.WriteFile(t, dir, "notes/a.yaml", "replicas: 3\n")
	got, order2, scores2 := marks()
	if refs := got["zebra-hashed"]; len(got) != 1 || len(refs) != 1 || refs[0] != "notes/a.yaml (replicas)" {
		t.Fatalf("changed content should mark only the hashed shard: %v", got)
	}
	if !equalStrings(order, order2) || !equalFloats(scores, scores2) {
		t.Errorf("marking must not change ranking: %v %v → %v %v", order, scores, order2, scores2)
	}
	shown, err := s.Show(ctx, dir, ShowRequest{IDs: []string{"zebra-hashed", "zebra-dated"}, Today: today})
	if err != nil {
		t.Fatal(err)
	}
	if d := shown.Docs[0]; !d.Drifted || len(d.DriftedSources) != 1 || shown.Docs[1].Drifted {
		t.Errorf("show: %+v / %+v", d.DriftedSources, shown.Docs[1].DriftedSources)
	}

	s.cfg.DriftCheck = false
	if got, _, _ := marks(); len(got) != 0 {
		t.Errorf("drift_check = false still marked: %v", got)
	}
	if shown, err := s.Show(ctx, dir, ShowRequest{IDs: []string{"zebra-hashed"}, Today: today}); err != nil || shown.Docs[0].Drifted {
		t.Errorf("drift_check = false still marked show: %v", err)
	}
}

// TestDriftedSourcesOrder: drifted_sources lists the changed refs in the
// order the shard writes them, on every call (it used to follow Go map
// order, which changes from call to call).
func TestDriftedSourcesOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := testutil.CopyFixture(t, "instance-basic")
	h := srcref.HashBytes([]byte("old\n"))
	var srcs string
	var want []string
	for _, name := range []string{"f", "c", "e", "a", "d", "b"} {
		ref := "notes/" + name + ".yaml"
		testutil.WriteFile(t, dir, ref, "new "+name+"\n")
		srcs += "  - { kind: file, ref: " + ref + ", at: 2026-10-01, hash: \"" + h + "\" }\n"
		want = append(want, ref)
	}
	testutil.WriteFile(t, dir, "knowledge/infra/drift/zebra-many.md", driftDoc("zebra-many", srcs))
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ix, _, err := index.Open(ctx, inst, index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	s := New(ix)
	for i := range 20 {
		res := query(t, s, "zebrafish", 5)
		if len(res.Hits) != 1 || !equalStrings(res.Hits[0].DriftedSources, want) {
			t.Fatalf("search run %d: drifted_sources %v, want %v", i, res.Hits[0].DriftedSources, want)
		}
		shown, err := s.Show(ctx, dir, ShowRequest{IDs: []string{"zebra-many"}, Today: today})
		if err != nil {
			t.Fatal(err)
		}
		if got := shown.Docs[0].DriftedSources; !equalStrings(got, want) {
			t.Fatalf("show run %d: drifted_sources %v, want %v", i, got, want)
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalFloats(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
