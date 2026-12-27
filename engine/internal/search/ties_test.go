package search

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// insertShards indexes one shard per id, all with the same title and body.
// Each batch is refreshed on its own, so batch order decides rowid order.
func insertShards(t *testing.T, dir string, ix *index.Index, title string, batches ...[]string) {
	t.Helper()
	for _, batch := range batches {
		for _, id := range batch {
			text := fmt.Sprintf("---\nid: %s\ntitle: %q\nsummary: \"Same text in every copy.\"\ntype: fact\ntags: [infra]\nstatus: active\ntrust: observed\ncreated: 2026-01-01\nupdated: 2026-01-01\n---\nUndo the previous release.\n", id, title)
			if err := os.WriteFile(filepath.Join(dir, "knowledge", "infra", "deploy", id+".md"), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if st, err := ix.Refresh(t.Context(), true); err != nil || st.Changed+st.Added != len(batch) {
			t.Fatalf("refresh: %+v %v", st, err)
		}
	}
}

// TestDenseTiesFollowID checks that two shards of identical text rank the
// same whichever of them the index saw first (know L-092).
func TestDenseTiesFollowID(t *testing.T) {
	t.Parallel()
	const a, b = "tie-twin-a", "tie-twin-b"
	for _, order := range [][]string{{a, b}, {b, a}} {
		dir, ix := openFixture(t)
		insertShards(t, dir, ix, "Undo a release", order[:1], order[1:])
		emb := &testutil.FakeEmbedder{}
		if _, err := ix.SyncVectors(t.Context(), emb, nil); err != nil {
			t.Fatal(err)
		}
		s := New(ix).WithEmbedder(emb)
		w, err := buildWhere(nil, Scope{Today: today})
		if err != nil {
			t.Fatal(err)
		}
		hits, _, err := s.denseTop(t.Context(), w, emb.EmbedQuery("undo previous"))
		if err != nil {
			t.Fatal(err)
		}
		var twins []denseHit
		for _, h := range hits {
			if h.id == a || h.id == b {
				twins = append(twins, h)
			}
		}
		if len(twins) != 2 || twins[0].cosine != twins[1].cosine {
			t.Fatalf("inserted %v: no tie to break: %+v", order, twins)
		}
		if twins[0].id != a {
			t.Errorf("inserted %v: dense order %s, %s; want id order", order, twins[0].id, twins[1].id)
		}
	}
}

// TestFuzzyCutFollowsID checks that a tie at the fuzzy candidate limit keeps
// the same names whatever order the index saw them in, ranked or not.
func TestFuzzyCutFollowsID(t *testing.T) {
	t.Parallel()
	var all []string
	for i := range fuzzyRowLimit + 20 {
		all = append(all, fmt.Sprintf("zqgadget-%03d", i))
	}
	half := len(all) / 2
	kept := map[bool][]string{}
	for i, batches := range [][][]string{{all[:half], all[half:]}, {all[half:], all[:half]}} {
		dir, ix := openFixture(t)
		insertShards(t, dir, ix, "Gadget", batches...)
		w, err := buildWhere(nil, Scope{Today: today})
		if err != nil {
			t.Fatal(err)
		}
		for _, ranked := range []bool{true, false} {
			word := []string{"zqgadget"}
			_, found, err := New(ix).fuzzyQuery(context.Background(), word, word, w, 0, ranked)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, id := range found {
				got = append(got, id)
			}
			slices.Sort(got)
			if len(got) != fuzzyRowLimit {
				t.Fatalf("ranked %v: %d names, want the limit %d", ranked, len(got), fuzzyRowLimit)
			}
			if i == 0 {
				kept[ranked] = got
			} else if !slices.Equal(got, kept[ranked]) {
				t.Errorf("ranked %v: the names kept depend on insertion order: %v, then %v", ranked, kept[ranked][:3], got[:3])
			}
		}
	}
}
