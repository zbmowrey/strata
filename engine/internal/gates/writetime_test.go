package gates

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/lint"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const (
	wtGates = `
[[gate]]
id = "strata-lint"
builtin = "strata-lint"
applies_to = ["knowledge/**/*.md"]
stages = ["edit", "stop", "commit", "ci"]
baseline = ".strata/baselines/strata-lint.json"
`
)

func shardText(id, body string) string {
	return "---\nid: " + id + "\ntitle: T\nsummary: S\ntype: fact\ntags: [x]\nstatus: active\ntrust: inferred\ncreated: 2026-01-01\nupdated: 2026-01-01\n---\n" + body + "\n"
}

func rulesOf(fs []finding.Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.File+" "+f.Rule)
	}
	slices.Sort(out)
	return out
}

// TestStrataLintStages runs the strata-lint gate at each stage with a scope:
// write-time findings block only as the stage's severity table says.
func TestStrataLintStages(t *testing.T) {
	t.Parallel()
	inst, dir := repo(t, map[string]string{
		"knowledge/a/b/legacy.md": shardText("legacy", "Old orphan."),
		File:                      wtGates,
	})
	testutil.WriteFile(t, dir, "knowledge/a/b/mine.md", shardText("mine", "New orphan."))
	ctx := context.Background()
	files := []string{"knowledge/a/b/legacy.md", "knowledge/a/b/mine.md"}
	own := lint.Scope{Session: "s", OwnKnown: true, Own: []string{"knowledge/a/b/mine.md"}}
	cases := []struct {
		stage    string
		scope    lint.Scope
		blocking []string
	}{
		{StageEdit, own, nil},
		{StageStop, own, []string{"knowledge/a/b/mine.md link/orphan"}},
		{StageStop, lint.Scope{}, []string{"knowledge/a/b/legacy.md link/orphan", "knowledge/a/b/mine.md link/orphan"}},
		{StageCommit, lint.Scope{}, []string{"knowledge/a/b/legacy.md link/orphan", "knowledge/a/b/mine.md link/orphan"}},
		{StageCI, lint.Scope{}, nil},
	}
	for _, c := range cases {
		rep, err := RunStage(ctx, inst, c.stage, files, StageOptions{Scope: c.scope, NoCache: true, Now: time.Now})
		if err != nil {
			t.Fatal(err)
		}
		if got := rulesOf(rep.Blocking); !slices.Equal(got, c.blocking) {
			t.Errorf("%s %+v: blocking %v, want %v", c.stage, c.scope, got, c.blocking)
		}
	}
}

// TestStrataLintBaseline baselines legacy write-time findings (D-025): they
// stop blocking at commit, and the edit stage, which does not run the
// orphan rule, never ratchets them away.
func TestStrataLintBaseline(t *testing.T) {
	t.Parallel()
	inst, dir := repo(t, map[string]string{
		"knowledge/a/b/legacy.md": shardText("legacy", "Old orphan. See [[peer]]."),
		"knowledge/a/b/peer.md":   shardText("peer", "Linked from legacy, so the sole-shard exemption does not apply."),
		File:                      wtGates,
	})
	cfg, err := Load(inst)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if n, err := AcceptBaseline(ctx, inst, cfg, "strata-lint", true); err != nil || n != 1 {
		t.Fatalf("accept: %d %v", n, err)
	}
	r := &Runner{Inst: inst, Cfg: cfg, Ratchet: true, NoCache: true}
	files := []string{"knowledge/a/b/legacy.md"}
	for _, stage := range []string{StageEdit, StageCommit, StageStop} {
		rep, err := r.Run(ctx, Request{Stage: stage, Files: files})
		if err != nil {
			t.Fatal(err)
		}
		if rep.Blocked() {
			t.Fatalf("%s: baselined legacy orphan blocked: %+v", stage, rep.Blocking)
		}
	}
	b, err := LoadBaseline(filepath.Join(dir, ".strata", "baselines", "strata-lint.json"), "strata-lint")
	if err != nil || len(b.Entries) != 1 {
		t.Fatalf("baseline ratcheted at the edit stage: %+v %v", b, err)
	}
	// Linking the shard fixes the finding; a commit-stage run ratchets it out.
	testutil.WriteFile(t, dir, "knowledge/a/b/linker.md", shardText("linker", "See [[legacy]]."))
	if _, err := r.Run(ctx, Request{Stage: StageCommit, Files: files}); err != nil {
		t.Fatal(err)
	}
	if b, _ = LoadBaseline(filepath.Join(dir, ".strata", "baselines", "strata-lint.json"), "strata-lint"); len(b.Entries) != 0 {
		t.Fatalf("baseline not shrunk: %+v", b)
	}
}

func TestStagedAdded(t *testing.T) {
	t.Parallel()
	_, dir := repo(t, map[string]string{"old.md": "x\n"})
	testutil.WriteFile(t, dir, "old.md", "changed\n")
	testutil.WriteFile(t, dir, "new.md", "y\n")
	testutil.WriteFile(t, dir, "untracked.md", "z\n")
	sh(t, dir, "git", "add", "old.md", "new.md")
	got, err := StagedAdded(context.Background(), dir)
	if err != nil || !slices.Equal(got, []string{"new.md"}) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := StagedAdded(context.Background(), t.TempDir()); err == nil {
		t.Fatal("outside a repository")
	}
}
