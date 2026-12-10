package knowledge

import (
	"errors"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
)

func TestNewShardDenseDuplicate(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	embedded := ""
	// cosine 0.96 with api-error-format, 0 with image-tagging.
	s.WithDense(&Dense{
		Threshold: 0.9,
		Embed:     func(text string) []float32 { embedded = text; return []float32{1, 0} },
		Vectors:   map[string][]float32{"api-error-format": {0.96, 0.28}, "image-tagging": {0, 1}},
	})
	in := NewShardInput{Path: "api/http/failure-document", Type: "fact", Title: "Failures are structured documents", Summary: "One shape.", Body: "The body text."}
	_, cands, err := s.NewShard(in)
	var dup *DuplicateError
	if !errors.As(err, &dup) || fail.CodeOf(err) != fail.Blocking || len(cands) != 1 || cands[0].ID != "api-error-format" {
		t.Fatalf("want a dense duplicate refusal: %v %+v", err, cands)
	}
	if c := cands[0]; c.Cosine != 0.96 || c.TitleDice != 0 || c.BodyJaccard != 0 || !strings.HasSuffix(c.Describe(), "embedding cosine 0.96") {
		t.Errorf("candidate: %+v %q", c, c.Describe())
	}
	if embedded != "Failures are structured documents One shape. \nThe body text." {
		t.Errorf("embedded text (the stored vectors' recipe): %q", embedded)
	}
	// distinct_from clears it; so does a threshold above the cosine.
	in.DistinctFrom = []string{"api-error-format"}
	if _, cands, err := s.NewShard(in); err != nil || len(cands) != 0 {
		t.Fatalf("distinct-from: %v %+v", err, cands)
	}
	in.DistinctFrom, in.Path = nil, "api/http/failure-document-2"
	in.Title = "Failure payloads share a single form"
	s.dense.Threshold = 0.97
	if _, cands, err := s.NewShard(in); err != nil || len(cands) != 0 {
		t.Fatalf("threshold 0.97: %v %+v", err, cands)
	}
	// No vectors: the model is never asked.
	s.WithDense(&Dense{Threshold: 0.9, Embed: func(string) []float32 { t.Error("embedded without stored vectors"); return nil }})
	in.Path, in.Title = "api/http/failure-document-3", "Problem payload layout"
	if _, _, err := s.NewShard(in); err != nil {
		t.Fatal(err)
	}
}

// TestNewShardRelated: neighbours between the advisory floor and the
// duplicate threshold are listed, nearest first, and never block.
func TestNewShardRelated(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	// cosine 0.96 with api-error-format, 0.8 with rate-limit-headers, 0 with image-tagging.
	s.WithDense(&Dense{
		Threshold: 0.9, Advisory: 0.5,
		Embed:   func(string) []float32 { return []float32{1, 0} },
		Vectors: map[string][]float32{"api-error-format": {0.96, 0.28}, "rate-limit-headers": {0.8, 0.6}, "image-tagging": {0, 1}},
	})
	in := NewShardInput{Path: "api/http/failure-document", Type: "fact", Title: "Failures are structured documents", Summary: "One shape.", Body: "The body text."}
	_, cands, err := s.NewShard(in)
	var dup *DuplicateError
	if !errors.As(err, &dup) || len(dup.Candidates) != 1 || len(cands) != 2 || cands[0].Related || !cands[1].Related || cands[1].ID != "rate-limit-headers" || cands[1].Cosine != 0.8 {
		t.Fatalf("want one duplicate, then one related shard: %v %+v", err, cands)
	}
	// Below the threshold nothing blocks; both neighbours are related, nearest first.
	s.dense.Threshold = 0.97
	rel, cands, err := s.NewShard(in)
	if err != nil || rel == "" || len(cands) != 2 || cands[0].ID != "api-error-format" || !cands[0].Related || cands[1].ID != "rate-limit-headers" {
		t.Fatalf("related shards must not block: %v %+v", err, cands)
	}
	// distinct_from removes a shard from the list; the refusal off leaves the list; the floor off leaves none.
	in.Path, in.Title, in.DistinctFrom = "api/http/failure-document-2", "Failure payloads share a single form", []string{"api-error-format"}
	s.dense.Threshold = 0
	if _, cands, err := s.NewShard(in); err != nil || len(cands) != 1 || cands[0].ID != "rate-limit-headers" {
		t.Fatalf("distinct-from, threshold 0: %v %+v", err, cands)
	}
	in.Path, in.Title, in.DistinctFrom = "api/http/failure-document-3", "Problem payload layout", nil
	s.dense.Threshold, s.dense.Advisory = 0.97, 0
	if _, cands, err := s.NewShard(in); err != nil || len(cands) != 0 {
		t.Fatalf("advisory 0: %v %+v", err, cands)
	}
}
