package lint

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/render"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const writetime = "../../testdata/lint-writetime"

// Paths in the lint-writetime fixture.
const (
	wtOrphan      = "knowledge/alpha/one/orphan.md"
	wtPlaceholder = "knowledge/alpha/one/placeholder.md"
	wtSelfOnly    = "knowledge/beta/two/self-only.md"
	wtLinker      = "knowledge/beta/two/linker.md"
	wtMine        = "knowledge/_inbox/20261110-100000-mine.md"
	wtOther       = "knowledge/_inbox/20261110-110000-other.md"
	wtHubAlpha    = "knowledge/_hubs/hub-alpha.md"
)

// TestWriteTimeGolden runs every stage-aware rule at every stage over the
// whole fixture: each rule × stage, own and other work, with and without
// session state (docs/spec/14 §2).
func TestWriteTimeGolden(t *testing.T) {
	t.Parallel()
	inst := open(t, writetime)
	cases := []struct {
		name string
		opt  Options
	}{
		{"none", Options{}},
		{"edit", Options{Stage: StageEdit}},
		{"stop-own", Options{Stage: StageStop, Scope: Scope{Session: "s-1", OwnKnown: true, Own: []string{wtOrphan, wtPlaceholder, wtOther}}}},
		{"stop-empty", Options{Stage: StageStop, Scope: Scope{Session: "s-9", OwnKnown: true}}},
		{"stop-fallback", Options{Stage: StageStop}},
		{"commit", Options{Stage: StageCommit, Scope: Scope{AddedKnown: true, Added: []string{wtOther}}}},
		{"commit-fallback", Options{Stage: StageCommit}},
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
			testutil.Golden(t, filepath.Join("testdata", "writetime-"+c.name+".golden"), b.Bytes())
		})
	}
}

// byRule indexes findings as "file rule severity".
func byRule(fs []finding.Finding) map[string]string {
	out := map[string]string{}
	for _, f := range fs {
		if f.Rule == RuleOrphan || f.Rule == RulePlaceholder || f.Rule == RuleUnfiled || f.Rule == RuleHubsStale {
			out[f.File+" "+f.Rule] = f.Severity
		}
	}
	return out
}

func TestOwnWorkBlocksOtherWorkAdvises(t *testing.T) {
	t.Parallel()
	rep, err := Run(open(t, writetime), Options{Stage: StageStop, Scope: Scope{Session: "s-1", OwnKnown: true, Own: []string{wtOrphan, wtPlaceholder, wtOther}}})
	if err != nil {
		t.Fatal(err)
	}
	got := byRule(rep.Findings)
	want := map[string]string{
		wtOrphan + " " + RuleOrphan:           finding.Error,   // own
		wtSelfOnly + " " + RuleOrphan:         finding.Warning, // another session's
		wtPlaceholder + " " + RulePlaceholder: finding.Error,
		wtMine + " " + RuleUnfiled:            finding.Error, // session: s-1
		wtOther + " " + RuleUnfiled:           finding.Error, // in the own-work set
		wtHubAlpha + " " + RuleHubsStale:      finding.Warning,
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

func TestNoStageMeansStructuralOnly(t *testing.T) {
	t.Parallel()
	rep, err := Run(open(t, writetime), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := byRule(rep.Findings); len(got) != 0 {
		t.Fatalf("write-time findings without a stage: %v", got)
	}
	// The pre-spec-14 fixture stays clean at every stage but its own legacy
	// gaps (orphans and inbox items are warnings at ci).
	rep, err = Run(open(t, "../../testdata/instance-basic"), Options{Stage: StageCI})
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := finding.Count(rep.Findings); e != 0 {
		var b bytes.Buffer
		_ = render.Findings(&b, rep.Findings)
		t.Fatalf("instance-basic at ci:\n%s", b.String())
	}
}

func TestHubScopeFollowsSelection(t *testing.T) {
	t.Parallel()
	inst := open(t, writetime)
	// A beta shard puts the beta hub and the index in scope, not the alpha hub.
	rep, err := Run(inst, Options{Stage: StageCommit, Paths: []string{wtLinker}})
	if err != nil {
		t.Fatal(err)
	}
	if got := byRule(rep.Findings); len(got) != 0 {
		t.Fatalf("beta selection: %v", got)
	}
	// An alpha shard puts the stale alpha hub in scope.
	rep, err = Run(inst, Options{Stage: StageCommit, Paths: []string{"knowledge/alpha/one/linked.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := byRule(rep.Findings); got[wtHubAlpha+" "+RuleHubsStale] != finding.Error || len(got) != 1 {
		t.Fatalf("alpha selection: %v", got)
	}
	// Selecting the hub itself.
	rep, err = Run(inst, Options{Stage: StageCI, Paths: []string{"knowledge/_hubs"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := byRule(rep.Findings); got[wtHubAlpha+" "+RuleHubsStale] != finding.Error || len(got) != 1 {
		t.Fatalf("hub selection: %v", got)
	}
}

func TestStaleIndexAndMissingHubs(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "lint-writetime")
	// A hand-added shard in a new domain: no hub file exists for it (creating
	// hubs is `strata hubs`' job), but the index no longer matches.
	testutil.WriteFile(t, dir, "knowledge/gamma/three/fresh-claim.md", "---\nid: fresh-claim\ntitle: Fresh\nsummary: New domain.\ntype: fact\ntags: [test]\nstatus: active\ntrust: inferred\ncreated: 2026-11-01\nupdated: 2026-11-01\n---\nSee [[linked]].\n")
	testutil.WriteFile(t, dir, "knowledge/_hubs/hub-empty.md", "---\nid: hub-empty\ntitle: Empty\nsummary: A hand-written hub without shards.\ntype: index\n---\n")
	rep, err := Run(open(t, dir), Options{Stage: StageCI})
	if err != nil {
		t.Fatal(err)
	}
	got := byRule(rep.Findings)
	for _, k := range []string{"knowledge/_hubs/index.md", "knowledge/_hubs/hub-empty.md", wtHubAlpha} {
		if got[k+" "+RuleHubsStale] != finding.Error {
			t.Errorf("%s not stale: %v", k, got)
		}
	}
	if _, ok := got["knowledge/_hubs/hub-gamma.md "+RuleHubsStale]; ok {
		t.Error("missing hub reported")
	}
}

func TestStageSeverityTable(t *testing.T) {
	t.Parallel()
	const e, w, none = finding.Error, finding.Warning, ""
	// rule → stage → {own, other} (docs/spec/14 §2).
	want := map[string]map[string][2]string{
		RuleOrphan:      {StageEdit: {none, none}, StageStop: {e, w}, StageCommit: {e, e}, StageCI: {w, w}},
		RulePlaceholder: {StageEdit: {w, w}, StageStop: {e, w}, StageCommit: {e, e}, StageCI: {e, e}},
		RuleUnfiled:     {StageEdit: {none, none}, StageStop: {e, w}, StageCommit: {e, w}, StageCI: {w, w}},
		RuleHubsStale:   {StageEdit: {none, none}, StageStop: {w, w}, StageCommit: {e, e}, StageCI: {e, e}},
	}
	for rule, stages := range want {
		for stage, sev := range stages {
			for i, own := range []bool{true, false} {
				got, ok := StageSeverity(rule, stage, own)
				if ok != (sev[i] != none) || got != sev[i] {
					t.Errorf("%s at %s (own=%v): %q %v, want %q", rule, stage, own, got, ok, sev[i])
				}
			}
		}
	}
	if _, ok := StageSeverity("id/duplicate", StageStop, true); ok {
		t.Error("structural rules have no stage severity")
	}
}

func TestPlaceholderMarkers(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]bool{
		"TODO: state the claim plainly.": true,
		"1. TODO":                        true,
		"- TODO  ":                       true,
		"TODO":                           true,
		"A TODO in prose.":               false,
		"TODOS are fine":                 false,
		"1. TODO later: write it":        false,
	} {
		if got := todoLine.MatchString(line); got != want {
			t.Errorf("%q: %v, want %v", line, got, want)
		}
	}
}

func TestUnparsableShardSkipsWriteTimeRules(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "lint-writetime")
	testutil.WriteFile(t, dir, "knowledge/alpha/one/broken.md", "---\nid: [\n---\nTODO: x\n")
	rep, err := Run(open(t, dir), Options{Stage: StageCommit, Paths: []string{"knowledge/alpha/one/broken.md"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range rep.Findings {
		if strings.HasPrefix(f.Rule, "shard/") || f.Rule == RuleOrphan {
			t.Errorf("unexpected %+v", f)
		}
	}
}

// A `shards:` list in a script manifest or project.md makes a shard
// reachable; supersedes does not (corpus.Reach, shared with fix-orphan).
func TestShardRefsAreInboundLinks(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "lint-writetime")
	testutil.WriteFile(t, dir, "scripts/alpha/tool/script.yaml", "id: tool\nsummary: A tool.\nshards: [orphan]\n")
	testutil.WriteFile(t, dir, "projects/p1/project.md", "---\nid: p1\nshards: [self-only]\n---\nBody.\n")
	fm := "---\nid: %s\ntitle: T %s\nsummary: S %s.\ntype: fact\ntags: [alpha]\nstatus: active\ntrust: inferred\ncreated: 2026-11-01\nupdated: 2026-11-01\n%s---\nBody.\n"
	testutil.WriteFile(t, dir, "knowledge/alpha/one/lonely.md", fmt.Sprintf(fm, "lonely", "lonely", "lonely", "superseded_by: later\n"))
	testutil.WriteFile(t, dir, "knowledge/alpha/one/later.md", fmt.Sprintf(fm, "later", "later", "later", "supersedes: [lonely]\n"))
	rep, err := Run(open(t, dir), Options{Stage: StageCI})
	if err != nil {
		t.Fatal(err)
	}
	orphans := map[string]bool{}
	for _, f := range rep.Findings {
		if f.Rule == RuleOrphan {
			orphans[f.File] = true
		}
	}
	if orphans[wtOrphan] || orphans[wtSelfOnly] {
		t.Errorf("shards: lists must count as inbound links: %v", orphans)
	}
	if !orphans["knowledge/alpha/one/lonely.md"] || !orphans["knowledge/alpha/one/later.md"] {
		t.Errorf("supersedes must not rescue a shard: %v", orphans)
	}
}

// The only live public shard cannot be an orphan at any stage: nothing
// exists to link to it (corpus.SoleShardExempt, shared with fix-orphan).
// Private and archived shards do not end the exemption; a second live public
// shard does, for both shards.
func TestSoleShardIsNotAnOrphan(t *testing.T) {
	t.Parallel()
	fm := "---\nid: %s\ntitle: T %s\nsummary: S %s.\ntype: fact\ntags: [alpha]\nstatus: %s\ntrust: inferred\ncreated: 2026-11-01\nupdated: 2026-11-01\n---\nBody.\n"
	first := "knowledge/alpha/one/first.md"
	base := map[string]string{
		".strata/config.toml":            "[engine]\nmin_version = \"0.1.0\"\n",
		first:                            fmt.Sprintf(fm, "first", "first", "first", "active"),
		"knowledge/_private/secret.md":   fmt.Sprintf(fm, "secret", "secret", "secret", "active"),
		"knowledge/_archive/a/b/gone.md": fmt.Sprintf(fm, "gone", "gone", "gone", "active"),
		"knowledge/alpha/one/old.md":     fmt.Sprintf(fm, "old", "old", "old", "deprecated"),
	}
	second := "knowledge/alpha/one/second.md"
	for _, tc := range []struct {
		name  string
		extra map[string]string
		want  []string
	}{
		{"sole", nil, nil},
		{"two", map[string]string{second: fmt.Sprintf(fm, "second", "second", "second", "draft")}, []string{first, second}},
	} {
		dir := t.TempDir()
		for p, c := range base {
			testutil.WriteFile(t, dir, p, c)
		}
		for p, c := range tc.extra {
			testutil.WriteFile(t, dir, p, c)
		}
		inst := open(t, dir)
		own := Scope{Session: "s-1", OwnKnown: true, Own: []string{first, second}}
		for _, opt := range []Options{
			{Stage: StageEdit, Paths: []string{first, second}},
			{Stage: StageStop, Scope: own},
			{Stage: StageCommit, Scope: Scope{AddedKnown: true, Added: []string{first, second}}},
			{Stage: StageCI},
		} {
			rep, err := Run(inst, opt)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, f := range rep.Findings {
				if f.Rule == RuleOrphan {
					got = append(got, f.File)
				}
			}
			want := tc.want
			if opt.Stage == StageEdit {
				want = nil // link/orphan does not run at edit
			}
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("%s at %s: link/orphan on %v, want %v", tc.name, opt.Stage, got, want)
			}
		}
	}
}
