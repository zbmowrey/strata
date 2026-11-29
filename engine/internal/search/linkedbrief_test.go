package search

import (
	"context"
	"strings"
	"testing"
)

// LinkedBrief keeps the requested document full and renders appended
// neighbors brief (summary + first paragraph).
func TestShowLinkedBrief(t *testing.T) {
	t.Parallel()
	dir, ix := openFixture(t)
	s := New(ix)
	full, err := s.Show(context.Background(), dir, ShowRequest{IDs: []string{"pytest-fixture-teardown"}, Links: 1})
	if err != nil || len(full.Docs) < 2 {
		t.Fatalf("fixture needs a linked neighbor: %+v %v", full, err)
	}
	brief, err := s.Show(context.Background(), dir, ShowRequest{IDs: []string{"pytest-fixture-teardown"}, Links: 1, LinkedBrief: true})
	if err != nil || len(brief.Docs) != len(full.Docs) {
		t.Fatalf("linked-brief changed the document set: %+v %v", brief, err)
	}
	if brief.Docs[0].Content != full.Docs[0].Content {
		t.Fatal("requested document must stay full")
	}
	for i := 1; i < len(brief.Docs); i++ {
		d := brief.Docs[i]
		if !d.Linked {
			t.Fatalf("doc %d should be linked", i)
		}
		want, err := s.Show(context.Background(), dir, ShowRequest{IDs: []string{d.ID}, Mode: ShowBrief})
		if err != nil || d.Content != want.Docs[0].Content || !strings.HasPrefix(d.Content, d.Summary) {
			t.Fatalf("linked doc %s not rendered brief: %q", d.ID, d.Content)
		}
	}
}

func TestWithSummary(t *testing.T) {
	t.Parallel()
	d := &ShownDoc{Summary: "A: b -> c.", Content: "Body text."}
	withSummary(d)
	if d.Content != "A: b -> c.\n\nBody text." {
		t.Fatalf("summary not prepended: %q", d.Content)
	}
	withSummary(d)
	if strings.Count(d.Content, "A: b -> c.") != 1 {
		t.Fatalf("summary duplicated: %q", d.Content)
	}
}
