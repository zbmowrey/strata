package index

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/srcref"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestFileHashes: a file is hashed once, then answered from the cache while
// its size and mtime hold; a changed file is read again; a held writer lock
// costs only the cache write.
func TestFileHashes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := testutil.CopyFixture(t, "instance-basic")
	ix, _ := mustOpen(t, openInst(t, dir), Options{})
	a := testutil.WriteFile(t, dir, "notes/a.yaml", "replicas: 2\n")
	sub := filepath.Join(dir, "notes")
	gone := filepath.Join(dir, "notes", "gone.yaml")
	ha := srcref.HashBytes([]byte("replicas: 2\n"))

	if got := ix.FileHashes(ctx, nil); len(got) != 0 {
		t.Fatalf("no paths: %v", got)
	}
	got := ix.FileHashes(ctx, []string{a, sub, gone})
	if len(got) != 1 || got[a].Hash != ha || got[a].Full != ha {
		t.Fatalf("first read: %v", got)
	}
	// Prove the next answer comes from the cache: plant a marker hash there.
	if _, err := ix.db.ExecContext(ctx, "UPDATE source_stat2 SET hash = 'cached' WHERE path = ?", a); err != nil {
		t.Fatal(err)
	}
	if got := ix.FileHashes(ctx, []string{a}); got[a].Hash != "cached" {
		t.Fatalf("unchanged size and mtime should hit the cache: %v", got)
	}
	// Same size, new mtime: read again and the cache row is replaced.
	testutil.WriteFile(t, dir, "notes/a.yaml", "replicas: 3\n")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(a, later, later); err != nil {
		t.Fatal(err)
	}
	hb := srcref.HashBytes([]byte("replicas: 3\n"))
	if got := ix.FileHashes(ctx, []string{a}); got[a].Hash != hb {
		t.Fatalf("changed file: %v", got)
	}
	var cached string
	if err := ix.db.QueryRowContext(ctx, "SELECT hash FROM source_stat2 WHERE path = ?", a).Scan(&cached); err != nil || cached != hb {
		t.Fatalf("cache row: %q %v", cached, err)
	}

	// Writer lock held elsewhere: still answers, does not wait, caches nothing.
	lock, err := fsutil.TryLock(ix.inst.Path(LockFile))
	if err != nil {
		t.Fatal(err)
	}
	b := testutil.WriteFile(t, dir, "notes/b.yaml", "b\n")
	if got := ix.FileHashes(ctx, []string{b}); got[b].Hash != srcref.HashBytes([]byte("b\n")) {
		t.Fatalf("locked: %v", got)
	}
	_ = lock.Unlock()
	var n int
	if err := ix.db.QueryRowContext(ctx, "SELECT count(*) FROM source_stat2 WHERE path = ?", b).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a locked index should skip the cache write: %d %v", n, err)
	}
}

// TestFileHashesMarkdownBody: a markdown file with frontmatter is answered
// with the body hash and the raw-bytes hash, from the cache too.
func TestFileHashesMarkdownBody(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := testutil.CopyFixture(t, "instance-basic")
	ix, _ := mustOpen(t, openInst(t, dir), Options{})
	raw := "---\nverified_at: 2026-10-01\n---\nclaim\n"
	p := testutil.WriteFile(t, dir, "notes/s.md", raw)
	want := srcref.Content{Hash: srcref.HashBytes([]byte("claim\n")), Full: srcref.HashBytes([]byte(raw))}
	for i := range 2 {
		if got := ix.FileHashes(ctx, []string{p}); got[p] != want {
			t.Fatalf("read %d: %+v, want %+v", i, got[p], want)
		}
	}
}
