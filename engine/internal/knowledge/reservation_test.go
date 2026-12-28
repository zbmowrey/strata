package knowledge

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/lint"
)

func TestConcurrentCapture(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t) // fixedNow freezes every timestamp.
	const n = 24
	type result struct {
		rel, source string
		err         error
	}
	start := make(chan struct{})
	results := make(chan result, n)
	for i := range n {
		go func() {
			<-start
			source := fmt.Sprintf("source-%03d", i)
			rel, err := s.Capture(CaptureInput{Text: "same words here", Source: "file:" + source})
			results <- result{rel, source, err}
		}()
	}
	close(start)
	saved := make(map[string]string)
	for range n {
		r := <-results
		if r.err != nil {
			t.Error(r.err)
			continue
		}
		saved[r.rel] = r.source
	}
	if len(saved) != n {
		t.Fatalf("got %d unique paths, want %d", len(saved), n)
	}
	for rel, source := range saved {
		if !strings.Contains(read(t, dir, rel), source) {
			t.Errorf("%s lost %s", rel, source)
		}
	}
}

func TestCorrectionPreflight(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	inbox := filepath.Join(dir, "knowledge", "_inbox")
	before, err := os.ReadDir(inbox)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"odd: name", "missing-shard", "odd: name"} {
		if _, err := s.Capture(CaptureInput{Text: "bad target", Type: "correction", Shard: id}); err == nil {
			t.Errorf("accepted %q", id)
		}
	}
	after, err := os.ReadDir(inbox)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) {
		t.Fatalf("inbox grew from %d to %d", len(before), len(after))
	}
}

func TestFilingReservations(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, target, existing string }{
		{"moved", "red/topic/http-timeouts", ""},
		{"new hub", "red/topic/hub-red", ""},
		{"existing shard", "red/topic/another", "hub-red"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, dir := newStore(t)
			if _, err := s.Move("http-timeouts", "changed-timeouts"); err != nil {
				t.Fatal(err)
			}
			if tc.existing != "" {
				if _, _, err := s.NewShard(NewShardInput{Path: "api/http/" + tc.existing, Type: "fact"}); err != nil {
					t.Fatal(err)
				}
			}
			rel, err := s.Capture(CaptureInput{Text: "unrelated evidence"})
			if err != nil {
				t.Fatal(err)
			}
			before := read(t, dir, rel)
			_, _, err = s.File(FileInput{Item: rel, New: NewShardInput{Path: tc.target, Title: "Different", Summary: "Other", DistinctFrom: []string{"changed-timeouts"}}})
			if err == nil {
				t.Fatal("file accepted reserved ID")
			}
			if read(t, dir, rel) != before {
				t.Fatal("changed inbox")
			}
			if _, err := os.Stat(s.abs("knowledge/" + tc.target + ".md")); !os.IsNotExist(err) {
				t.Fatal("published shard")
			}
		})
	}
}

func TestLegacyAliasCollision(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	rel := "knowledge/api/http/http-timeouts.md"
	body := read(t, dir, rel)
	if _, err := s.Move("http-timeouts", "changed-timeouts"); err != nil {
		t.Fatal(err)
	}
	if err := s.writeFile(rel, []byte(body)); err != nil {
		t.Fatal(err)
	}
	rep, err := lint.Run(s.inst, lint.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range rep.Findings {
		if f.Rule == "alias/shadowed" && strings.Contains(f.File, "changed-timeouts") && strings.Contains(f.Message, rel) {
			return
		}
	}
	t.Fatal("no diagnostic naming both files")
}
