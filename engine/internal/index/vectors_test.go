package index

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func vectorRows(t *testing.T, ix *Index) map[string]string {
	t.Helper()
	rows, err := ix.DB().QueryContext(context.Background(), "SELECT d.id, v.model FROM vectors v JOIN docs d ON d.rowid = v.doc")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id, model string
		if err := rows.Scan(&id, &model); err != nil {
			t.Fatal(err)
		}
		out[id] = model
	}
	return out
}

func TestSyncVectors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := testutil.CopyFixture(t, "instance-basic")
	ix, _ := mustOpen(t, openInst(t, dir), Options{})
	emb := &testutil.FakeEmbedder{}
	have, eligible, err := ix.VectorCounts(ctx, "fake")
	if err != nil || have != 0 || eligible == 0 {
		t.Fatalf("before: %d/%d %v", have, eligible, err)
	}
	var announced int
	st, err := ix.SyncVectors(ctx, emb, func(n int) { announced = n })
	if err != nil || st.Embedded != eligible || announced != eligible {
		t.Fatalf("sync: %+v announced %d eligible %d %v", st, announced, eligible, err)
	}
	vecs := vectorRows(t, ix)
	if _, ok := vecs["ci-cache-keys"]; !ok {
		t.Fatalf("shard without vector: %v", vecs)
	}
	if _, ok := vecs["20261101-120000-retry-budget"]; !ok {
		t.Fatal("inbox item without vector")
	}
	var scripts int
	if err := ix.DB().QueryRowContext(ctx, "SELECT count(*) FROM vectors v JOIN docs d ON d.rowid = v.doc WHERE d.kind NOT IN "+VectorKindsSQL).Scan(&scripts); err != nil || scripts != 0 {
		t.Fatalf("non-knowledge vectors: %d %v", scripts, err)
	}
	// Nothing to do: no embedding, no lock needed.
	calls := emb.Calls.Load()
	if st, err := ix.SyncVectors(ctx, emb, nil); err != nil || st.Embedded != 0 || emb.Calls.Load() != calls {
		t.Fatalf("idempotent: %+v %v", st, err)
	}
	// A changed shard is re-embedded; a removed one loses its vector.
	p := filepath.Join(dir, "knowledge", "testing", "ci", "ci-cache-keys.md")
	raw, _ := os.ReadFile(p)
	if err := os.WriteFile(p, append(raw, []byte("\nMore about stale caches.\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "knowledge", "testing", "ci", "coverage-floor.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := ix.Refresh(ctx, true); err != nil {
		t.Fatal(err)
	}
	if have, eligible, _ = ix.VectorCounts(ctx, "fake"); have != eligible-1 {
		t.Fatalf("after edit: %d/%d", have, eligible)
	}
	if st, err := ix.SyncVectors(ctx, emb, nil); err != nil || st.Embedded != 1 {
		t.Fatalf("re-embed: %+v %v", st, err)
	}
	if _, ok := vectorRows(t, ix)["coverage-floor"]; ok {
		t.Fatal("removed shard kept its vector")
	}
	var orphans int
	if err := ix.DB().QueryRowContext(ctx, "SELECT count(*) FROM vectors WHERE doc NOT IN (SELECT rowid FROM docs)").Scan(&orphans); err != nil || orphans != 0 {
		t.Fatalf("orphan vectors: %d %v", orphans, err)
	}
	// Another model's vectors are dropped and replaced.
	other := &testutil.FakeEmbedder{Model: "other"}
	st, err = ix.SyncVectors(ctx, other, nil)
	if err != nil || st.Dropped != eligible || st.Embedded != eligible {
		t.Fatalf("model switch: %+v %v", st, err)
	}
	for id, m := range vectorRows(t, ix) {
		if m != "other" {
			t.Fatalf("%s kept model %s", id, m)
		}
	}
}

// A bounded sync does part of the work; repeating it finishes, also when the
// time is up before the first document.
func TestSyncVectorsUpTo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, tc := range map[string]struct {
		lim  VectorLimit
		step int
	}{
		"count": {VectorLimit{Max: 40}, 40}, // more than one batch
		"time":  {VectorLimit{Budget: 1}, 1},
	} {
		dir := testutil.CopyFixture(t, "instance-basic")
		ix, _ := mustOpen(t, openInst(t, dir), Options{})
		emb := &testutil.FakeEmbedder{}
		_, eligible, err := ix.VectorCounts(ctx, "fake")
		if err != nil || eligible <= 40 {
			t.Fatalf("%s: eligible %d %v", name, eligible, err)
		}
		for left, pass := eligible, 1; left > 0; pass++ {
			want := min(tc.step, left)
			left -= want
			st, err := ix.SyncVectorsUpTo(ctx, emb, tc.lim, nil)
			if err != nil || st.Embedded != want || st.Left != left {
				t.Fatalf("%s: pass %d: %+v want %d left %d: %v", name, pass, st, want, left, err)
			}
			if have, _, err := ix.VectorCounts(ctx, "fake"); err != nil || have != eligible-left {
				t.Fatalf("%s: pass %d stored %d of %d: %v", name, pass, have, eligible, err)
			}
		}
	}
}

func TestSyncVectorsSkipsWhenLocked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := testutil.CopyFixture(t, "instance-basic")
	inst := openInst(t, dir)
	ix, _ := mustOpen(t, inst, Options{})
	lock, err := fsutil.TryLock(inst.Path(LockFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Unlock() }()
	st, err := ix.SyncVectors(ctx, &testutil.FakeEmbedder{}, nil)
	if err != nil || !st.Skipped || st.Embedded != 0 {
		t.Fatalf("%+v %v", st, err)
	}
	if _, err := ix.vectorText(vecTodo{src: "knowledge/gone.md", kind: "shard"}); err == nil {
		t.Fatal("vanished file embedded")
	}
}

func TestVectorCodecAndText(t *testing.T) {
	t.Parallel()
	v := []float32{0, 1.5, -2.25, 3e-7}
	if got := DecodeVector(nil, EncodeVector(v)); !slices.Equal(got, v) {
		t.Fatalf("roundtrip %v", got)
	}
	r := Record{Title: "T", Summary: "S", Aliases: []string{"a", "b"}, Body: "body"}
	if got := VectorText(&r); got != "T S a b\nbody" {
		t.Fatalf("%q", got)
	}
}
