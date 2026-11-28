package garden

import (
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestRenderDigestHeading(t *testing.T) {
	t.Parallel()
	root, wt := t.TempDir(), t.TempDir()
	testutil.WriteFile(t, root, ".strata/garden/runs/r1/progress.json", `{"run":"r1","order":["a"],"tasks":{"a":{"status":"done","note":"filed"}}}`)
	s := &Session{Run: "r1", Worktree: wt, Attempt: 1}
	if d := RenderDigest(root, s); !strings.HasPrefix(d, "## Garden r1\n") || !strings.Contains(d, "- `a` — filed") {
		t.Fatalf("no summary:\n%s", d)
	}
	testutil.WriteFile(t, wt, summaryFile, "## Garden 2026-11-14 14:09\n\nFiled one item.\n")
	if d := RenderDigest(root, s); strings.Count(d, "## Garden") != 1 || !strings.HasPrefix(d, "## Garden 2026-11-14") {
		t.Fatalf("duplicate heading:\n%s", d)
	}
}

// TestDigestGolden: the engine-rendered digest lists questions, retired
// shards (user-stated flagged), done and skipped tasks, and the write-time
// lapses section: lapse tasks by type and the abandoned stops this run
// covered (after the previous finished run started, before this one did).
func TestDigestGolden(t *testing.T) {
	t.Parallel()
	root, wt := t.TempDir(), t.TempDir()
	plan := Plan{V: 1, Generated: "2026-11-20", Tasks: []Task{
		newTask(FileInbox, Low, "", []string{"20261101-a"}, map[string]any{"deferred": "waits for the owner"}),
		newTask(FixOrphan, Low, "", []string{"lonely"}, map[string]any{"legacy": true}),
		newTask(FixOrphan, Low, "", []string{"fresh"}, nil),
		newTask(ArchiveExpired, Low, "", []string{"node-price"}, map[string]any{"trust": trustUserStated}),
		newTask(ArchiveSuperseded, Low, "", []string{"ingress-v1"}, map[string]any{"trust": "observed"}),
		newTask(AgingDraft, Question, "", []string{"autoscaler"}, nil),
		newTask(ReverifyStale, Low, "", []string{"pool-size"}, nil),
	}}
	plan.finish(nil)
	if err := initRun(root, "20261120-0900", &plan); err != nil {
		t.Fatal(err)
	}
	prog, err := LoadProgress(root, "20261120-0900")
	if err != nil {
		t.Fatal(err)
	}
	for id, st := range map[string]*TaskState{
		"file-inbox:20261101-a":         {Status: TaskDone, Note: "filed into retry-budget"},
		"fix-orphan:lonely":             {Status: TaskDone, Note: "linked from pool-size"},
		"fix-orphan:fresh":              {Status: TaskSkipped, Note: "touched by an open PR"},
		"archive-expired:node-price":    {Status: TaskDone, Note: "expired 2026-10-31"},
		"archive-superseded:ingress-v1": {Status: TaskDone},
		"aging-draft:autoscaler":        {Status: TaskEscalated, Note: "q-20261120-autoscaler"},
		"reverify-stale:pool-size":      {Status: TaskDone, Note: "verified against app/db.py"},
	} {
		prog.Tasks[id] = st
	}
	if err := writeProgress(root, prog); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, root, HistoryFile,
		`{"run":"20261110-0900","attempt":1,"started":"2026-11-10T09:00:00Z","ended":"2026-11-10T10:00:00Z","outcome":"pr"}`+"\n"+
			`{"run":"20261120-0900","attempt":1,"started":"2026-11-20T09:00:00Z","outcome":"started"}`+"\n")
	for _, l := range []Lapse{
		{At: "2026-11-09T12:00:00Z", Session: "before-last-run", Rules: []string{"strata-lint/link/orphan"}, Paths: []string{"knowledge/a/b/old.md"}},
		{At: "2026-11-15T12:00:00Z", Session: "s-1", Rules: []string{"strata-lint/link/orphan", "strata-lint/inbox/unfiled"}, Paths: []string{"knowledge/ops/x/fresh.md", "knowledge/_inbox/20261115-b.md"}},
		{At: "2026-11-21T12:00:00Z", Session: "after-this-run-started", Rules: []string{"strata-lint/shard/placeholder"}, Paths: []string{"knowledge/a/b/new.md"}},
	} {
		if err := AppendLapse(root, l); err != nil {
			t.Fatal(err)
		}
	}
	s := &Session{Run: "20261120-0900", Worktree: wt, Attempt: 1, Started: "2026-11-20T09:00:00Z"}
	testutil.Golden(t, "testdata/digest.golden.md", []byte(RenderDigest(root, s)))
	if open, err := UnresolvedLapses(&config.Instance{Root: root}); err != nil || len(open) != 2 {
		t.Fatalf("unresolved lapses before this run finishes: %+v %v", open, err)
	}
}

func TestDigestWithoutLapses(t *testing.T) {
	t.Parallel()
	root, wt := t.TempDir(), t.TempDir()
	testutil.WriteFile(t, root, ".strata/garden/runs/r1/progress.json", `{"run":"r1","order":["a"],"tasks":{"a":{"status":"done"}}}`)
	d := RenderDigest(root, &Session{Run: "r1", Worktree: wt, Attempt: 1})
	if !strings.Contains(d, "### Write-time lapses: 0 (target 0)\n") || strings.Contains(d, "A non-zero count") {
		t.Fatalf("zero lapses section:\n%s", d)
	}
}
