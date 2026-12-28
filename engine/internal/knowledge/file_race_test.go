package knowledge

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const otherItem = "knowledge/_inbox/other.md"

// Both sessions finish their duplicate search before either publishes.
func TestNewFilingRace(t *testing.T) {
	t.Parallel()
	for _, topic := range []string{"http", "other"} {
		t.Run(topic, func(t *testing.T) {
			t.Parallel()
			s, dir := newStore(t)
			inboxWith(t, dir, itemSources2)
			testutil.WriteFile(t, dir, otherItem, strings.ReplaceAll(read(t, dir, fileItem), "partner", "other"))
			ready := make(chan struct{}, 2)
			release := make(chan struct{})
			s.WithDense(&Dense{Threshold: 1, Vectors: map[string][]float32{"unused": {1}}, Embed: func(string) []float32 {
				ready <- struct{}{}
				<-release
				return []float32{1}
			}})
			inputs := []FileInput{{Item: fileItem, New: NewShardInput{Path: "api/http/racing", Force: true}}, {Item: otherItem, New: NewShardInput{Path: "api/" + topic + "/racing", Force: true}}}
			var errs [2]error
			var wg sync.WaitGroup
			for i, in := range inputs {
				wg.Go(func() { _, _, errs[i] = s.File(in) })
			}
			for range inputs {
				select {
				case <-ready:
				case <-time.After(5 * time.Second):
					close(release)
					wg.Wait()
					t.Fatalf("duplicate search blocked: %v", errs)
				}
			}
			close(release)
			wg.Wait()
			if (errs[0] == nil) == (errs[1] == nil) {
				t.Fatalf("want one winner: %v", errs)
			}
			for i, in := range inputs {
				if errs[i] != nil {
					_ = read(t, dir, in.Item)
					continue
				}
				if _, err := os.Stat(s.abs(in.Item)); !os.IsNotExist(err) {
					t.Fatalf("winner input: %v", err)
				}
				if !strings.Contains(read(t, dir, "knowledge/"+in.New.Path+".md"), []string{"partner", "other"}[i]+".example") {
					t.Fatal("lost winner source")
				}
			}
		})
	}
}

func TestFilingEditor(t *testing.T) {
	t.Parallel()
	for _, target := range []string{fileItem, fileShard, "knowledge/api/http/racing.md"} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			s, dir := newStore(t)
			inboxWith(t, dir, itemSources2)
			in := FileInput{Item: fileItem, New: NewShardInput{Path: "api/http/racing", Force: true}}
			if target == fileShard {
				in = FileInput{Item: fileItem, Into: "http-timeouts", NoteOnly: true}
			}
			s.now = func() time.Time {
				testutil.WriteFile(t, dir, target, "KEEP-EDIT\n")
				return fixedNow()
			}
			_, _, err := s.File(in)
			if err == nil || !itemExists(dir) || read(t, dir, target) != "KEEP-EDIT\n" {
				t.Fatalf("lost edit or input: %v", err)
			}
		})
	}
}

// The clock is called after reading the target, before committing its sources.
func TestMergeWriter(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	inboxWith(t, dir, itemSources2)
	testutil.WriteFile(t, dir, otherItem, strings.ReplaceAll(read(t, dir, fileItem), "partner", "other"))
	s.now = func() time.Time {
		lock, err := fsutil.TryLock(s.abs(LockFile))
		if lock != nil {
			_ = lock.Unlock()
		}
		if !errors.Is(err, fsutil.ErrLocked) {
			t.Error("target merge is unlocked")
		}
		return fixedNow()
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, item := range []string{fileItem, otherItem} {
		go func() {
			<-start
			_, _, err := s.File(FileInput{Item: item, Into: "http-timeouts", NoteOnly: true})
			results <- err
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil || b != nil {
		t.Fatal(a, b)
	}
	for _, ref := range []string{"partner.example", "other.example", "README.md"} {
		if strings.Count(read(t, dir, fileShard), ref) != 1 {
			t.Errorf("missing or repeated %s", ref)
		}
	}
}

func TestStaleDefer(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	inboxWith(t, dir, itemSources2)
	item, err := s.readInbox(fileItem)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []FileInput{{Item: fileItem, Defer: "later"}, {Item: fileItem, Drop: "obsolete"}} {
		if _, _, err = s.File(in); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.fileDefer(item, "later", &FileResult{}); err == nil || itemExists(dir) {
		t.Fatal("defer resurrected drop")
	}
	if _, _, err = s.File(FileInput{Item: fileItem, Defer: "again"}); err == nil {
		t.Fatal("deferred absent item")
	}
}
