package cli

import (
	"encoding/binary"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestSearchDuringEdits: searches that refresh the index themselves, run
// while shards are edited, never fail or lose a result, and every edit is
// findable afterwards (know R-16 S-1).
func TestSearchDuringEdits(t *testing.T) {
	t.Parallel()
	const readers, edits = 4, 40
	dir := testutil.CopyFixture(t, "instance-basic")
	var shards []string
	err := filepath.WalkDir(filepath.Join(dir, "knowledge"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".md") && !strings.HasPrefix(d.Name(), "_") {
			shards = append(shards, p)
		}
		return err
	})
	if err != nil || len(shards) == 0 {
		t.Fatalf("%d shards (%v)", len(shards), err)
	}
	if _, errOut, code := run(t, "--root", dir, "search", "fixture teardown"); code != 0 {
		t.Fatalf("first search: code=%d stderr=%s", code, errOut)
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	for range readers {
		wg.Go(func() {
			for {
				out, errOut, code := run(t, "--root", dir, "search", "fixture teardown", "--limit", "3")
				if code != 0 || !strings.Contains(out, "pytest-fixture-teardown") || strings.Contains(errOut, "index unavailable") {
					t.Errorf("search during edits: code=%d out=%q stderr=%q", code, out, errOut)
					return
				}
				if _, errOut, code := run(t, "--root", dir, "show", "pytest-fixture-teardown", "--brief"); code != 0 {
					t.Errorf("show during edits: code=%d stderr=%q", code, errOut)
					return
				}
				select {
				case <-done:
					return
				default:
				}
			}
		})
	}
	word := func(i int) string { return fmt.Sprintf("zqedit%03dx", i) }
	for i := range edits {
		if err := appendFile(shards[i%len(shards)], "\n"+word(i)+"\n"); err != nil {
			t.Error(err)
			break
		}
		_, errOut, code := run(t, "--root", dir, "search", word(i))
		if code != 0 && code != 3 { // 3 = no results: another process is still indexing this edit
			t.Errorf("search after edit %d: code=%d stderr=%q", i, code, errOut)
		}
	}
	close(done)
	wg.Wait()
	for i := range edits {
		id := strings.TrimSuffix(filepath.Base(shards[i%len(shards)]), ".md")
		if out, errOut, code := run(t, "--root", dir, "--strict-fresh", "search", word(i)); code != 0 || !strings.Contains(out, id) {
			t.Errorf("edit %d of %s lost: code=%d out=%q stderr=%q", i, id, code, out, errOut)
		}
	}
}

func appendFile(path, s string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(s); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// TestSearchHealsDamagedPage overwrites every page of the index in turn. A
// search must give the same results as before the damage, never an error or a
// full-scan ranking, and must leave an index that needs no further repair
// (know R-16 S-3).
func TestSearchHealsDamagedPage(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	search := func() (string, string) {
		t.Helper()
		out, errOut, code := run(t, "--root", dir, "search", "fixture teardown", "--limit", "5", "--format", "jsonl")
		if code != 0 {
			t.Errorf("code=%d stderr=%s", code, errOut)
		}
		return out, errOut
	}
	want, _ := search()
	db := filepath.Join(dir, index.DBFile)
	sound, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	size := int(binary.BigEndian.Uint16(sound[16:18]))
	healed := 0
	for page := range len(sound) / size {
		raw := append([]byte(nil), sound...)
		for i := page * size; i < (page+1)*size; i++ {
			raw[i] = 0xA5
		}
		_ = os.Remove(db + "-wal")
		_ = os.Remove(db + "-shm")
		if err := os.WriteFile(db, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		out, errOut := search()
		if out != want || strings.Contains(errOut, "index unavailable") {
			t.Errorf("page %d damaged: stderr=%q\n got %s\nwant %s", page+1, errOut, out, want)
		}
		if strings.Contains(errOut, "index was corrupt") {
			healed++
			if _, errOut := search(); errOut != "" {
				t.Errorf("page %d: the search after the repair says %q", page+1, errOut)
			}
		}
	}
	if healed == 0 {
		t.Error("no damaged page was noticed, so this test proves nothing")
	}
}
