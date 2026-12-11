package knowledge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/srcref"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const stampHead = "---\nid: %ID%\ntitle: Stamp probe   # keep this comment\nsummary: Stamp probe.\ntype: fact\ntags:   [garden, k8s]\nstatus: active\ntrust: observed\ncreated: 2026-10-01\nupdated: 2026-10-01\n"

// stampDoc writes a shard whose sources block is given verbatim.
func stampDoc(t *testing.T, dir, id, sources string) string {
	t.Helper()
	rel := "knowledge/infra/stamp/" + id + ".md"
	testutil.WriteFile(t, dir, rel, strings.ReplaceAll(stampHead, "%ID%", id)+sources+"verified_at: 2026-10-02\n---\nBody stays.\n")
	return rel
}

func stamp(t *testing.T, s *Store, in StampInput) *StampResult {
	t.Helper()
	res, err := s.Stamp(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// TestStampRoundTrip: only the hash and at of file sources change; every
// other byte of the shard (comments, spacing, key order, the other
// sources, updated and verified_at) is kept, in each list style.
func TestStampRoundTrip(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	testutil.WriteFile(t, dir, "notes/a.yaml", "replicas: 2\n")
	testutil.WriteFile(t, dir, "notes/b.md", "b\n")
	ha, hb := srcref.HashBytes([]byte("replicas: 2\n")), srcref.HashBytes([]byte("b\n"))
	for name, tc := range map[string]struct{ before, after string }{
		"flow-items": {
			"sources:\n" +
				"  - {kind: file, ref: \"notes/a.yaml (replicas, at: 2)\", at: 2026-10-01}\n" +
				"  - { kind: url, ref: \"https://x.example/a,b\", at: 2026-10-01 }\n" +
				"  - { kind: file, ref: 'notes/a.yaml#it''s', at: 2026-10-01, hash: \"xxh3:0000000000000000\" }\n" +
				"  - { kind: file, ref: notes/a.yaml }\n",
			"sources:\n" +
				"  - {kind: file, ref: \"notes/a.yaml (replicas, at: 2)\", at: 2026-11-07, hash: \"" + ha + "\"}\n" +
				"  - { kind: url, ref: \"https://x.example/a,b\", at: 2026-10-01 }\n" +
				"  - { kind: file, ref: 'notes/a.yaml#it''s', at: 2026-11-07, hash: \"" + ha + "\" }\n" +
				"  - { kind: file, ref: notes/a.yaml, at: 2026-11-07, hash: \"" + ha + "\" }\n",
		},
		"block-maps": {
			"sources:\n" +
				"- kind: file\n  ref:  notes/a.yaml\n  at: 2026-10-01\n" +
				"- kind: session\n  ref: s-1\n" +
				"- ref: \"notes/b.md\"\n  kind: file\n  hash: \"xxh3:0000000000000000\"\n",
			"sources:\n" +
				"- kind: file\n  ref:  notes/a.yaml\n  at: 2026-11-07\n  hash: \"" + ha + "\"\n" +
				"- kind: session\n  ref: s-1\n" +
				"- ref: \"notes/b.md\"\n  kind: file\n  hash: \"" + hb + "\"\n  at: 2026-11-07\n",
		},
		// A flow list is re-rendered as a block list (as `file --into` does).
		"flow-list": {
			"sources: [{ kind: file, ref: notes/a.yaml, at: 2026-10-01 }, { kind: user, ref: owner }]\n",
			"sources:\n  - { kind: file, ref: notes/a.yaml, at: 2026-11-07, hash: \"" + ha + "\" }\n  - { kind: user, ref: owner }\n",
		},
		// A comment inside an item defeats the line editor: same fallback.
		"commented": {
			"sources:\n  - kind: file\n    # checked by hand\n    ref: notes/a.yaml\n",
			"sources:\n  - { kind: file, ref: notes/a.yaml, at: 2026-11-07, hash: \"" + ha + "\" }\n",
		},
	} {
		rel := stampDoc(t, dir, "stamp-"+name, tc.before)
		before := read(t, dir, rel)
		res := stamp(t, s, StampInput{IDs: []string{"stamp-" + name}})
		if len(res.Written) != 1 || res.Written[0] != rel {
			t.Fatalf("%s: written %v", name, res.Written)
		}
		if diff := cmp.Diff(strings.Replace(before, tc.before, tc.after, 1), read(t, dir, rel)); diff != "" {
			t.Errorf("%s (-want +got):\n%s", name, diff)
		}
		// Stamping again changes nothing.
		if res := stamp(t, s, StampInput{IDs: []string{"stamp-" + name}}); len(res.Written) != 0 || res.Stamped != 0 || res.Unchanged == 0 {
			t.Errorf("%s: second stamp: %+v", name, res)
		}
	}
}

// TestStampSkips: sources that do not name one existing file are counted
// by reason and left alone; --keep-dates and --missing-only narrow the write.
func TestStampSkips(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	testutil.WriteFile(t, dir, "notes/a.yaml", "replicas: 2\n")
	old := "xxh3:0000000000000000"
	rel := stampDoc(t, dir, "stamp-skips", "sources:\n"+
		"  - { kind: file, ref: notes/a.yaml, at: 2026-10-01 }\n"+
		"  - { kind: file, ref: notes/a.yaml#x, at: 2026-10-01, hash: \""+old+"\" }\n"+
		"  - { kind: file, ref: notes/gone.yaml, at: 2026-10-01 }\n"+
		"  - { kind: file, ref: notes, at: 2026-10-01 }\n"+
		"  - { kind: file, ref: \"notes/*.yaml\", at: 2026-10-01 }\n"+
		"  - { kind: file, ref: \"notes/{a,b}.yaml\", at: 2026-10-01 }\n"+
		"  - { kind: file, ref: \"notes/a.yaml, b.yaml\", at: 2026-10-01 }\n"+
		"  - { kind: file, ref: \""+dir+" nope:notes/a.yaml\", at: 2026-10-01 }\n"+
		"  - { kind: url, ref: \"https://x.example\", at: 2026-10-01 }\n"+
		"  - { kind: session, ref: s-1 }\n"+
		"  - { kind: commit, ref: abc1234 }\n"+
		"  - { kind: file, ref: \"laravel-rust@0.1.4:src/foo.rs\", at: 2026-10-01 }\n")
	before := read(t, dir, rel)
	res := stamp(t, s, StampInput{IDs: []string{"stamp-skips"}, MissingOnly: true, KeepDates: true})
	want := map[string]int{SkipHasHash: 1, SkipMissing: 1, SkipDirectory: 1, SkipUnresolvable: 3, SkipUnreadable: 1, SkipNotFile: 3, SkipVersioned: 1}
	if diff := cmp.Diff(want, res.Skipped); diff != "" || res.Stamped != 1 || len(res.Details) != 11 || res.Shards != 1 {
		t.Fatalf("skips (-want +got):\n%s\n%+v", diff, res)
	}
	ha := srcref.HashBytes([]byte("replicas: 2\n"))
	wantDoc := strings.Replace(before, "ref: notes/a.yaml, at: 2026-10-01 }", "ref: notes/a.yaml, at: 2026-10-01, hash: \""+ha+"\" }", 1)
	if diff := cmp.Diff(wantDoc, read(t, dir, rel)); diff != "" {
		t.Errorf("--keep-dates --missing-only (-want +got):\n%s", diff)
	}
	// Without --missing-only the stale hash is replaced (a re-verify).
	if res := stamp(t, s, StampInput{IDs: []string{"stamp-skips"}, KeepDates: true}); res.Stamped != 1 || res.Unchanged != 1 || strings.Contains(read(t, dir, rel), old) {
		t.Errorf("re-stamp: %+v", res)
	}

	if _, err := s.Stamp(context.Background(), StampInput{}); fail.CodeOf(err) != fail.Usage {
		t.Errorf("no ids: %v", err)
	}
	if _, err := s.Stamp(context.Background(), StampInput{IDs: []string{"stamp-skips"}, All: true}); fail.CodeOf(err) != fail.Usage {
		t.Errorf("ids and --all: %v", err)
	}
	if _, err := s.Stamp(context.Background(), StampInput{IDs: []string{"no-such-shard"}}); fail.CodeOf(err) != fail.Partial {
		t.Errorf("unknown id: %v", err)
	}
}

// TestStampOneSource: --source stamps the named source only; the shard's
// other sources keep their hash and date, and are not counted.
func TestStampOneSource(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	testutil.WriteFile(t, dir, "notes/a.yaml", "replicas: 2\n")
	testutil.WriteFile(t, dir, "notes/b.md", "b\n")
	testutil.WriteFile(t, dir, ".git/HEAD", "ref: refs/heads/main\n") // the instance is a git work tree
	ha, hb := srcref.HashBytes([]byte("replicas: 2\n")), srcref.HashBytes([]byte("b\n"))
	old := "xxh3:0000000000000000"
	src := "sources:\n" +
		"  - { kind: file, ref: \"notes/a.yaml (replicas)\", at: 2026-10-01, hash: \"" + old + "\" }\n" +
		"  - { kind: file, ref: notes/b.md, at: 2026-10-01, hash: \"" + old + "\" }\n" +
		"  - { kind: file, ref: notes/b.md@f509f54, at: 2026-10-01 }\n" +
		"  - { kind: file, ref: notes/gone.yaml, at: 2026-10-01 }\n" +
		"  - { kind: session, ref: s-1 }\n"
	rel := stampDoc(t, dir, "stamp-one", src)
	stampDoc(t, dir, "stamp-other", "sources:\n  - { kind: file, ref: notes/b.md, at: 2026-10-01 }\n")
	before := read(t, dir, rel)

	// Refused before anything is written: an unknown ref, or --all.
	for name, in := range map[string]StampInput{
		"unknown":      {IDs: []string{"stamp-one"}, Sources: []string{"notes/a.yaml"}},
		"one unknown":  {IDs: []string{"stamp-one"}, Sources: []string{"notes/b.md", "notes/none.md"}},
		"with --all":   {All: true, Sources: []string{"notes/b.md"}},
		"other shard":  {IDs: []string{"stamp-other"}, Sources: []string{"notes/gone.yaml"}},
		"empty source": {IDs: []string{"stamp-one"}, Sources: []string{""}},
	} {
		if _, err := s.Stamp(context.Background(), in); fail.CodeOf(err) != fail.Usage {
			t.Errorf("%s: %v", name, err)
		}
	}
	if read(t, dir, rel) != before {
		t.Fatal("a refused run wrote the shard")
	}

	res := stamp(t, s, StampInput{IDs: []string{"stamp-one"}, Sources: []string{"notes/b.md"}})
	want := strings.Replace(before, "ref: notes/b.md, at: 2026-10-01, hash: \""+old+"\"", "ref: notes/b.md, at: 2026-11-07, hash: \""+hb+"\"", 1)
	if diff := cmp.Diff(want, read(t, dir, rel)); diff != "" || res.Stamped != 1 || res.Unchanged != 0 || len(res.Details) != 0 {
		t.Fatalf("one source (-want +got):\n%s\n%+v", diff, res)
	}
	// Several, the path@sha form included; a skipped one is still reported.
	res = stamp(t, s, StampInput{IDs: []string{"stamp-one"}, Sources: []string{"notes/a.yaml (replicas)", " notes/b.md@f509f54 ", "notes/gone.yaml"}})
	want = strings.Replace(want, "at: 2026-10-01, hash: \""+old+"\"", "at: 2026-11-07, hash: \""+ha+"\"", 1)
	want = strings.Replace(want, "ref: notes/b.md@f509f54, at: 2026-10-01", "ref: notes/b.md@f509f54, at: 2026-11-07, hash: \""+hb+"\"", 1)
	if diff := cmp.Diff(want, read(t, dir, rel)); diff != "" || res.Stamped != 2 || res.Skipped[SkipMissing] != 1 || len(res.Details) != 1 {
		t.Fatalf("three sources (-want +got):\n%s\n%+v", diff, res)
	}
	// With several shards the ref is stamped wherever it is cited.
	res = stamp(t, s, StampInput{IDs: []string{"stamp-one", "stamp-other"}, Sources: []string{"notes/b.md"}})
	if res.Stamped != 1 || res.Unchanged != 1 || len(res.Written) != 1 || res.Shards != 2 {
		t.Errorf("two shards: %+v", res)
	}
}

// TestStampAllSkipsDrifted: a bulk stamp never blesses a source whose own
// evidence says the file already changed; stamping it by id does.
func TestStampAllSkipsDrifted(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	fresh := testutil.WriteFile(t, dir, "notes/fresh.md", "fresh\n")
	stale := testutil.WriteFile(t, dir, "notes/stale.md", "stale\n")
	for p, day := range map[string]int{fresh: 1, stale: 20} {
		at := time.Date(2026, 10, day, 12, 0, 0, 0, time.Local)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	rel := stampDoc(t, dir, "stamp-all", "sources:\n"+
		"  - { kind: file, ref: notes/fresh.md, at: 2026-10-05 }\n"+
		"  - { kind: file, ref: notes/stale.md, at: 2026-10-05 }\n"+
		"  - { kind: file, ref: notes/fresh.md#h, at: 2026-10-05, hash: \"xxh3:0000000000000000\" }\n")
	res := stamp(t, s, StampInput{All: true, KeepDates: true})
	if res.Skipped[SkipDrifted] != 2 || res.Shards < 2 {
		t.Fatalf("--all: %+v", res)
	}
	got := read(t, dir, rel)
	if !strings.Contains(got, "ref: notes/fresh.md, at: 2026-10-05, hash: \""+srcref.HashBytes([]byte("fresh\n"))+"\" }") ||
		!strings.Contains(got, "ref: notes/stale.md, at: 2026-10-05 }") || !strings.Contains(got, "xxh3:0000000000000000") {
		t.Errorf("--all wrote:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "knowledge", "_archive")); err == nil {
		for _, w := range res.Written {
			if strings.Contains(w, "/_archive/") {
				t.Errorf("--all touched an archived shard: %s", w)
			}
		}
	}
	if res := stamp(t, s, StampInput{IDs: []string{"stamp-all"}}); res.Stamped != 3 {
		t.Errorf("by id: %+v", res)
	}
}

func TestFlowFields(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]int{
		` kind: file, ref: "a, b: c", at: 2026-01-01 `: 3,
		`kind: file, ref: it's, tags: [a, b]`:          3,
		`kind: file, ref: 'a ''b'', c'`:                2,
		`kind: file, ref: "esc \" , x"`:                2,
		`"kind": file`:                                 -1,
		`kind: file, ref: "open`:                       -1,
		`kind: file, ref: [a`:                          -1,
	} {
		got, ok := flowFields(in)
		if (want < 0) == ok || (ok && len(got) != want) {
			t.Errorf("flowFields(%q) = %v, %v; want %d", in, got, ok, want)
		}
	}
}
