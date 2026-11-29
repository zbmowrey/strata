package lint

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/render"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const similar = "../../testdata/lint-similar"

// Paths in the lint-similar fixture.
const (
	simAgain  = "knowledge/db/pool/pool-size-again.md"
	simSize   = "knowledge/db/pool/pool-size.md"
	simThread = "knowledge/db/pool/pool-thread.md"
	simTags   = "knowledge/db/cache/cache-tags.md"
)

// TestSimilarGolden runs dup/candidate and tag/new at every stage: own and
// other work, with and without session state (docs/spec/14 §2).
func TestSimilarGolden(t *testing.T) {
	t.Parallel()
	inst := open(t, similar)
	own := Scope{Session: "s-1", OwnKnown: true, Own: []string{simAgain, simTags}}
	cases := []struct {
		name string
		opt  Options
	}{
		{"none", Options{}},
		{"edit", Options{Stage: StageEdit}},
		{"stop-own", Options{Stage: StageStop, Scope: own}},
		{"stop-fallback", Options{Stage: StageStop}},
		{"commit", Options{Stage: StageCommit, Paths: []string{simAgain, simTags}}},
		{"ci", Options{Stage: StageCI}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			rep, err := Run(inst, c.opt)
			if err != nil {
				t.Fatal(err)
			}
			var b bytes.Buffer
			if err := render.Findings(&b, rep.Findings); err != nil {
				t.Fatal(err)
			}
			testutil.Golden(t, filepath.Join("testdata", "similar-"+c.name+".golden"), b.Bytes())
		})
	}
}

func TestDupCandidateSeverity(t *testing.T) {
	t.Parallel()
	rep, err := Run(open(t, similar), Options{Stage: StageStop, Scope: Scope{OwnKnown: true, Own: []string{simAgain, simTags}}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range rep.Findings {
		if f.Rule == RuleDupCandidate || f.Rule == RuleTagNew {
			got[f.File+" "+f.Rule] = f.Severity
		}
	}
	want := map[string]string{
		simAgain + " " + RuleDupCandidate:                          finding.Error,   // own work
		simSize + " " + RuleDupCandidate:                           finding.Warning, // another session's
		simThread + " " + RuleDupCandidate:                         finding.Warning,
		simTags + " " + RuleTagNew:                                 finding.Warning,
		"knowledge/_private/db/pool/pool-private.md " + RuleTagNew: finding.Warning,
	}
	for k, sev := range want {
		if got[k] != sev {
			t.Errorf("%s: severity %q, want %q", k, got[k], sev)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("unexpected finding %s", k)
		}
	}
}

func TestLoadVocabulary(t *testing.T) {
	t.Parallel()
	v, err := LoadVocabulary(open(t, similar))
	if err != nil || len(v) != 1 || !v["deliberate"] {
		t.Fatalf("%v %v", v, err)
	}
	if v, err := LoadVocabulary(open(t, writetime)); err != nil || len(v) != 0 {
		t.Fatalf("absent: %v %v", v, err)
	}
	dir := testutil.CopyFixture(t, "lint-writetime")
	testutil.WriteFile(t, dir, VocabularyFile+"/x", "")
	if _, err := LoadVocabulary(open(t, dir)); err == nil {
		t.Fatal("unreadable vocabulary")
	}
	if _, err := Run(open(t, dir), Options{Stage: StageStop}); err == nil {
		t.Fatal("Run with an unreadable vocabulary")
	}
}
