package index

import (
	"context"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestShardVectors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := testutil.CopyFixture(t, "instance-basic")
	inst := openInst(t, dir)
	// No index file: nothing stored, and none is created.
	if got, err := StoredShardVectors(ctx, inst, "fake"); err != nil || got != nil {
		t.Fatalf("no index: %v %v", got, err)
	}
	testutil.WriteFile(t, dir, "knowledge/_archive/api/http/gone-shard.md", "---\nid: gone-shard\ntitle: Gone\nsummary: S.\ntype: fact\ntags: [api]\nstatus: archived\ntrust: inferred\ncreated: 2026-01-01\nupdated: 2026-01-01\n---\nArchived body.\n")
	ix, _ := mustOpen(t, inst, Options{})
	if got, err := ix.ShardVectors(ctx, "fake"); err != nil || len(got) != 0 {
		t.Fatalf("before embedding: %v %v", got, err)
	}
	if _, err := ix.SyncVectors(ctx, &testutil.FakeEmbedder{}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := StoredShardVectors(ctx, inst, "fake")
	if err != nil || len(got) == 0 {
		t.Fatalf("stored: %d %v", len(got), err)
	}
	for i, sv := range got {
		if i > 0 && got[i-1].ID >= sv.ID {
			t.Fatalf("not sorted by id: %s then %s", got[i-1].ID, sv.ID)
		}
		if sv.ID == "gone-shard" || sv.ID == "20261101-120000-retry-budget" {
			t.Errorf("%s is not a live shard", sv.ID)
		}
		if len(sv.Vec) == 0 || sv.Title == "" || sv.Path == "" || sv.Type == "" {
			t.Errorf("incomplete: %+v", sv)
		}
	}
	if other, err := ix.ShardVectors(ctx, "another-model"); err != nil || len(other) != 0 {
		t.Fatalf("vectors of another model: %v %v", other, err)
	}
}
