package knowledge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const (
	fileItem  = "knowledge/_inbox/20261107-110000-retry-cap.md"
	fileShard = "knowledge/api/http/http-timeouts.md"
)

// inboxWith writes an inbox item with sources and tags.
func inboxWith(t *testing.T, dir, sources string) {
	t.Helper()
	testutil.WriteFile(t, dir, fileItem, "---\ntype: gotcha\ncaptured: 2026-11-07T11:00:00Z\nsession: s-1\nproject: _adhoc\ntags: [retries]\nsources: "+sources+
		"\n---\nThe partner API caps retries at three per minute per client; a fourth returns 429 for ten minutes.\n")
}

const itemSources2 = `[{ kind: url, ref: "https://partner.example/limits", at: 2026-11-07 }, { kind: file, ref: "README.md", at: 2026-06-01 }]`

// itemExists reports whether the inbox item is still there.
func itemExists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(fileItem)))
	return err == nil
}

// TestFileInto: --into appends the item's new sources to a shard the
// session edited (block lists keep their lines), bumps updated and deletes
// the item; --note-only skips the own-work requirement.
func TestFileInto(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	inboxWith(t, dir, itemSources2)
	if _, _, err := s.File(FileInput{Item: fileItem, Into: "http-timeouts"}); fail.CodeOf(err) != fail.Usage || !strings.Contains(err.Error(), "not edited in this session") {
		t.Fatalf("not own work: %v", err)
	}
	res, _, err := s.File(FileInput{Item: fileItem, Into: "http-timeouts", Own: []string{fileShard}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != FileInto || res.Shard != "http-timeouts" || res.Written[0] != fileShard || res.Removed[0] != fileItem || itemExists(dir) {
		t.Fatalf("result %+v", res)
	}
	testutil.Golden(t, "testdata/file-into.golden", []byte(read(t, dir, fileShard)))
	// A flow list (and a missing key) becomes a block list; known sources are skipped.
	inboxWith(t, dir, itemSources2)
	const flow = "knowledge/testing/pytest/flow-sources.md"
	testutil.WriteFile(t, dir, flow, "---\nid: flow-sources\ntitle: Flow sources\nsummary: S.\ntype: fact\ntags: [testing]\nstatus: active\ntrust: inferred\ncreated: 2026-11-01\nupdated: 2026-11-01\nsources: [{ kind: file, ref: README.md }]\n---\nBody.\n")
	if _, _, err := s.File(FileInput{Item: fileItem, Into: "flow-sources", NoteOnly: true}); err != nil {
		t.Fatal(err)
	}
	testutil.Golden(t, "testdata/file-into-flow.golden", []byte(read(t, dir, flow)))
	// No new sources: only updated changes.
	merged := read(t, dir, flow)
	testutil.WriteFile(t, dir, flow, strings.Replace(merged, "updated: 2026-11-07", "updated: 2026-11-02", 1))
	testutil.WriteFile(t, dir, fileItem, "---\ntype: fact\ncaptured: 2026-11-07T11:00:00Z\nsources: [{ kind: file, ref: README.md }]\n---\nx\n")
	if _, _, err := s.File(FileInput{Item: fileItem, Into: "flow-sources", NoteOnly: true}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, flow); got != merged {
		t.Fatalf("known sources only: want updated bumped, sources unchanged:\n%s", got)
	}
	lintClean(t, dir)
}

func TestFileNew(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	inboxWith(t, dir, itemSources2)
	res, cands, err := s.File(FileInput{Item: fileItem, New: NewShardInput{Path: "api/http/partner-retry-cap", Title: "Partner API allows three retries a minute"}})
	if err != nil || len(cands) != 0 {
		t.Fatal(err, cands)
	}
	if res.Outcome != FileNew || res.Shard != "partner-retry-cap" || itemExists(dir) {
		t.Fatalf("result %+v", res)
	}
	testutil.Golden(t, "testdata/file-new.golden", []byte(read(t, dir, res.Written[0])))
	// The duplicate check runs on the item's text: the same capture again is blocked.
	inboxWith(t, dir, "[]")
	_, cands, err = s.File(FileInput{Item: fileItem, New: NewShardInput{Path: "api/http/partner-retry-cap-2", Type: "fact", Title: "Retry cap"}})
	if fail.CodeOf(err) != fail.Blocking || len(cands) != 1 || cands[0].ID != "partner-retry-cap" || !itemExists(dir) {
		t.Fatalf("duplicate: %v %+v", err, cands)
	}
	res, cands, err = s.File(FileInput{Item: fileItem, New: NewShardInput{Path: "api/http/partner-retry-cap-2", Type: "fact", Title: "Retry cap", Force: true}})
	if err != nil || len(cands) != 1 || len(res.Candidates) != 1 {
		t.Fatalf("force: %v %+v", err, cands)
	}
	// An item without a type becomes a fact.
	testutil.WriteFile(t, dir, fileItem, "---\ncaptured: 2026-11-07T11:00:00Z\n---\nUntyped note about an unrelated subject entirely.\n")
	if res, _, err = s.File(FileInput{Item: fileItem, New: NewShardInput{Path: "misc/notes/untyped-note"}}); err != nil || !strings.Contains(read(t, dir, res.Written[0]), "\ntype: fact\n") {
		t.Fatalf("untyped: %v", err)
	}
}

func TestFileNewRejectsSkippedDirectory(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"scratch/http/partner-retry-cap", "api/http/vendor/partner-retry-cap"} {
		t.Run(target, func(t *testing.T) {
			s, dir := newStore(t)
			inboxWith(t, dir, itemSources2)
			_, _, err := s.File(FileInput{Item: fileItem, New: NewShardInput{Path: target}})
			if fail.CodeOf(err) != fail.Usage || !strings.Contains(err.Error(), "skips directory") {
				t.Errorf("file into skipped directory: %v", err)
			}
			if !itemExists(dir) {
				t.Error("inbox item was removed")
			}
			if _, err := os.Stat(filepath.Join(dir, "knowledge", target+".md")); !os.IsNotExist(err) {
				t.Errorf("expected no shard, stat returned %v", err)
			}
		})
	}
}

func TestFileDeferAndDrop(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	inboxWith(t, dir, "[]")
	res, _, err := s.File(FileInput{Item: fileItem, Defer: "  needs the owner's call on the limit  "})
	if err != nil || res.Written[0] != fileItem || len(res.Removed) != 0 {
		t.Fatal(err, res)
	}
	testutil.Golden(t, "testdata/file-defer.golden", []byte(read(t, dir, fileItem)))
	res, _, err = s.File(FileInput{Item: fileItem, Drop: "already in the partner docs"})
	if err != nil || res.Removed[0] != fileItem || itemExists(dir) {
		t.Fatal(err, res)
	}
	tel := read(t, dir, ".strata/telemetry/2026-11-07.jsonl")
	for _, want := range []string{`"event":"file"`, `"outcome":"defer"`, `"outcome":"drop"`, `"reason":"already in the partner docs"`, `"type":"gotcha"`} {
		if !strings.Contains(tel, want) {
			t.Errorf("telemetry lacks %s:\n%s", want, tel)
		}
	}
	if strings.Count(tel, `"reason"`) != 1 {
		t.Error("only a drop logs its reason")
	}
	lintClean(t, dir)
}

func TestFileErrors(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	inboxWith(t, dir, "[]")
	testutil.WriteFile(t, dir, "knowledge/_inbox/20261107-100000-broken.md", "---\ntype: [\n---\nx\n")
	testutil.WriteFile(t, dir, "knowledge/_archive/api/http/gone-shard.md", "---\nid: gone-shard\ntitle: Gone\nsummary: S.\ntype: fact\ntags: [api]\nstatus: archived\ntrust: inferred\ncreated: 2026-01-01\nupdated: 2026-01-01\n---\nx\n")
	cases := []struct {
		in   FileInput
		code int
	}{
		{FileInput{Item: fileItem}, fail.Usage},
		{FileInput{Item: fileItem, Defer: "a", Drop: "b"}, fail.Usage},
		{FileInput{Item: fileItem, Defer: "a", NoteOnly: true}, fail.Usage},
		{FileInput{Item: fileShard, Drop: "x"}, fail.Usage},
		{FileInput{Item: "knowledge/_inbox/missing.md", Drop: "x"}, fail.Partial},
		{FileInput{Item: "knowledge/_inbox/20261107-100000-broken.md", Drop: "x"}, fail.Usage},
		{FileInput{Item: fileItem, Into: "no-such-shard", NoteOnly: true}, fail.Partial},
		{FileInput{Item: fileItem, Into: "gone-shard", NoteOnly: true}, fail.Usage},
		{FileInput{Item: fileItem, New: NewShardInput{Path: "bad"}}, fail.Usage},
	}
	for _, c := range cases {
		if _, _, err := s.File(c.in); fail.CodeOf(err) != c.code {
			t.Errorf("%+v: %v (code %d, want %d)", c.in, err, fail.CodeOf(err), c.code)
		}
	}
	if !itemExists(dir) {
		t.Fatal("a failed filing deleted the item")
	}
}
