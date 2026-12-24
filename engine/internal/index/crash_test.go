package index

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// crashDirEnv makes the test binary act as the process that
// TestKilledMidRefresh kills: it refreshes the instance at this path.
const crashDirEnv = "STRATA_TEST_CRASH_DIR"

// crashReady is the file the child creates once its refresh is written but
// not committed.
const crashReady = ".strata/mid-refresh"

func TestMain(m *testing.M) {
	if dir := os.Getenv(crashDirEnv); dir != "" {
		if err := stallMidRefresh(dir); err != nil {
			panic(err)
		}
		return
	}
	os.Exit(m.Run())
}

// stallMidRefresh does what Refresh does up to the commit, then waits to be
// killed while it holds the writer lock and the open transaction.
func stallMidRefresh(dir string) error {
	ctx := context.Background()
	inst, err := config.Open(dir, "")
	if err != nil {
		return err
	}
	ix, _, err := Open(ctx, inst, Options{NoRefresh: true})
	if err != nil {
		return err
	}
	// A tiny page cache makes SQLite write uncommitted pages to disk.
	ix.db.SetMaxOpenConns(1)
	if _, err := ix.db.ExecContext(ctx, "PRAGMA cache_size = 5"); err != nil {
		return err
	}
	lock, err := fsutil.TryLock(inst.Path(LockFile))
	if err != nil {
		return err
	}
	defer func() { _ = lock.Unlock() }() // keeps the lock file open: a collected Lock would release it
	files, known, err := ix.scan(ctx)
	if err != nil {
		return err
	}
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	w, err := newWriter(ctx, tx)
	if err != nil {
		return err
	}
	var st Stats
	if err := w.applyChanges(ctx, ix.readChanges(diff(files, known).candidates), known, &st); err != nil {
		return err
	}
	if err := os.WriteFile(inst.Path(crashReady), nil, 0o600); err != nil {
		return err
	}
	time.Sleep(time.Minute)
	return fmt.Errorf("nobody killed the refresh")
}

// addShards writes n new shards, each holding the word quokka and 60 words of
// its own, so that indexing 100 of them needs well over 20 new pages.
func addShards(t *testing.T, dir string, n int) {
	t.Helper()
	for i := range n {
		id := fmt.Sprintf("late-shard-%03d", i)
		var body strings.Builder
		for w := range 60 {
			fmt.Fprintf(&body, " okapi%03dword%02d", i, w)
		}
		testutil.WriteFile(t, dir, "knowledge/zoo/late/"+id+".md",
			"---\nid: "+id+"\ntitle: Late "+id+"\nsummary: s\ntype: fact\n---\nquokka"+body.String()+"\n")
	}
}

func countQuokka(t *testing.T, ix *Index) int {
	t.Helper()
	var n int
	if err := ix.DB().QueryRowContext(context.Background(), "SELECT count(*) FROM docs_fts WHERE docs_fts MATCH 'quokka'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// assertSound checks that SQLite finds no damage and that the index equals a
// cold rebuild.
func assertSound(t *testing.T, ix *Index) {
	t.Helper()
	ctx := context.Background()
	var res string
	if err := ix.DB().QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&res); err != nil || res != "ok" {
		t.Fatalf("integrity_check = %q (%v)", res, err)
	}
	got := dump(t, ix.DB())
	if _, err := ix.Rebuild(ctx); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(got, dump(t, ix.DB())); diff != "" {
		t.Fatalf("recovered index != rebuild (-recovered +rebuild):\n%s", diff)
	}
}

// TestKilledMidRefresh: a refresh killed with SIGKILL before its commit
// leaves nothing behind that the next open does not roll back, and its lock
// dies with it (know R-16 S-2).
func TestKilledMidRefresh(t *testing.T) {
	t.Parallel()
	const added = 100
	dir := testutil.CopyFixture(t, "instance-basic")
	inst := openInst(t, dir)
	ix, _ := mustOpen(t, inst, Options{})
	if err := ix.Close(); err != nil {
		t.Fatal(err)
	}
	addShards(t, dir, added)
	committed, err := os.ReadFile(filepath.Join(dir, DBFile))
	if err != nil {
		t.Fatal(err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(t.Context(), exe)
	child.Env = append(os.Environ(), crashDirEnv+"="+dir)
	var stderr bytes.Buffer
	child.Stderr = &stderr
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(inst.Path(crashReady)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = child.Process.Kill()
			_ = child.Wait()
			t.Fatalf("the child never got to the end of its refresh: %s", stderr.String())
		}
	}
	if _, err := fsutil.TryLock(inst.Path(LockFile)); err == nil {
		t.Fatal("the child does not hold the writer lock")
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait() // reports the kill
	wal, _ := os.ReadFile(filepath.Join(dir, DBFile+"-wal"))
	if raw, err := os.ReadFile(filepath.Join(dir, DBFile)); err != nil || (len(wal) == 0 && bytes.Equal(raw, committed)) {
		t.Fatalf("the kill left no uncommitted pages on disk, so this test proves nothing (%v)", err)
	}

	snap, _ := mustOpen(t, inst, Options{NoRefresh: true})
	if n := countQuokka(t, snap); n != 0 {
		t.Fatalf("%d uncommitted shards are visible", n)
	}
	ix, st := mustOpen(t, inst, Options{})
	if st.Skipped || st.Added != added || len(ix.Events) != 0 {
		t.Fatalf("refresh after the kill: %+v events %v", st, ix.Events)
	}
	if n := countQuokka(t, ix); n != added {
		t.Fatalf("%d of %d shards findable", n, added)
	}
	assertSound(t, ix)
}

// TestDiskFullDuringRefresh: a refresh that runs out of space fails, leaves
// the last committed index readable, and succeeds once there is space again
// (know R-16 S-5). max_page_count makes SQLite return the same SQLITE_FULL
// as a full disk, on any platform.
func TestDiskFullDuringRefresh(t *testing.T) {
	t.Parallel()
	const added = 100
	ctx := context.Background()
	dir := testutil.CopyFixture(t, "instance-basic")
	ix, _ := mustOpen(t, openInst(t, dir), Options{})
	before := dump(t, ix.DB())
	ix.db.SetMaxOpenConns(1) // the pragma holds for one connection
	limitPages := func(n int) {
		t.Helper()
		if _, err := ix.DB().ExecContext(ctx, fmt.Sprintf("PRAGMA max_page_count = %d", n)); err != nil {
			t.Fatal(err)
		}
	}
	var pages int
	if err := ix.DB().QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	limitPages(pages + 20)
	// A tiny page cache puts uncommitted pages on disk before space runs out.
	if _, err := ix.DB().ExecContext(ctx, "PRAGMA cache_size = 5"); err != nil {
		t.Fatal(err)
	}
	addShards(t, dir, added)
	if _, err := ix.Refresh(ctx, false); err == nil || !strings.Contains(err.Error(), "disk is full") {
		t.Fatalf("refresh on a full disk: %v", err)
	}
	if diff := cmp.Diff(before, dump(t, ix.DB())); diff != "" {
		t.Fatalf("the failed refresh changed the index (-before +after):\n%s", diff)
	}
	limitPages(1 << 30)
	if st, err := ix.Refresh(ctx, false); err != nil || st.Added != added {
		t.Fatalf("refresh after space was freed: %+v %v", st, err)
	}
	if n := countQuokka(t, ix); n != added {
		t.Fatalf("%d of %d shards findable", n, added)
	}
	assertSound(t, ix)
}
