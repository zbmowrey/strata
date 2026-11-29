package hubs

import (
	"bytes"
	"strings"
	"testing"
)

func TestBlockOrdering(t *testing.T) {
	t.Parallel()
	got := Block([]Entry{
		{ID: "b", Topic: "small", Summary: "B.", Updated: "2026-01-01"},
		{ID: "c", Topic: "big", Summary: "C.", Updated: "2026-01-01"},
		{ID: "a", Topic: "big", Summary: "A.", Updated: "2026-02-01"},
		{ID: "d", Topic: "big", Summary: "D.", Updated: "2026-01-01"},
	})
	want := "## big  (3)\n- [[a]] — A.\n- [[c]] — C.\n- [[d]] — D.\n\n## small  (1)\n- [[b]] — B.\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if Block(nil) != "_No active shards in this domain._\n" {
		t.Fatal("empty block")
	}
}

func TestTruncateAtWordBoundary(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("word ", 30)
	got := truncateRunes(long, 100)
	if !strings.HasSuffix(got, "word…") || len([]rune(got)) > 100 {
		t.Fatalf("%q", got)
	}
	if truncateRunes("short", 100) != "short" {
		t.Fatal("short summary changed")
	}
}

func TestDomainPreservesIntroAndIndex(t *testing.T) {
	t.Parallel()
	entries := []Entry{{ID: "x", Topic: "t", Summary: "X.", Updated: "2026-01-01"}}
	fresh, summary := Domain(nil, "ci-cd", entries)
	if !strings.Contains(string(fresh), "title: Ci Cd\n") || summary != "Map of everything known about ci-cd in this repository." {
		t.Fatalf("new hub:\n%s (%q)", fresh, summary)
	}
	again, _ := Domain(fresh, "ci-cd", entries)
	if !bytes.Equal(again, fresh) {
		t.Fatal("regenerating a current hub changed it")
	}
	hand := []byte("---\nid: hub-ci-cd\ntitle: CI\nsummary: Mine.\ntype: index\n---\nIntro stays.\n")
	out, summary := Domain(hand, "ci-cd", entries)
	if !strings.HasPrefix(string(out), string(hand)) || summary != "Mine." || !strings.Contains(string(out), "- [[x]] — X.") {
		t.Fatalf("hand-written hub:\n%s", out)
	}
	idx := string(Index([]string{"a", "b"}, map[string]int{"a": 2}, map[string]string{"a": "A hub.", "b": "B hub."}))
	if !strings.Contains(idx, "- [[hub-a]] — 2 shards — A hub.\n- [[hub-b]] — 0 shards — B hub.\n") {
		t.Fatalf("index:\n%s", idx)
	}
}

func TestNames(t *testing.T) {
	t.Parallel()
	if d, ok := DomainOf(FileName("infra")); !ok || d != "infra" {
		t.Fatal("round trip")
	}
	for _, n := range []string{"index.md", "hub-x.txt", "notes.md"} {
		if _, ok := DomainOf(n); ok {
			t.Errorf("%s is not a hub", n)
		}
	}
	for rel, want := range map[string]bool{"a/b/c.md": true, "a/b/c/d.md": true, "a/c.md": false, "_archive/a/b/c.md": false} {
		if _, _, ok := Listed(rel, "active"); ok != want {
			t.Errorf("Listed(%s) = %v", rel, ok)
		}
	}
	for _, st := range []string{"superseded", "archived"} {
		if _, _, ok := Listed("a/b/c.md", st); ok {
			t.Errorf("%s listed", st)
		}
	}
	if d, topic, _ := Listed("a/b/c.md", "draft"); d != "a" || topic != "b" {
		t.Fatal("domain/topic")
	}
}
