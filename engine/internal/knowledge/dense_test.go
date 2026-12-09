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
