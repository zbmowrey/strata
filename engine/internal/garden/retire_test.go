package garden

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/lint"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// miniInstance writes a config and shards (path → content) into a temp dir.
func miniInstance(t *testing.T, cfg string, files map[string]string) *config.Instance {
	t.Helper()
	root := t.TempDir()
	testutil.WriteFile(t, root, ".strata/config.toml", "[engine]\nmin_version = \"0.1.0\"\n"+cfg)
	for p, c := range files {
		testutil.WriteFile(t, root, p, c)
	}
	inst, err := config.Open(root, "")
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

func planOf(t *testing.T, inst *config.Instance) *Plan {
	t.Helper()
	p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func taskIDs(p *Plan, types ...string) []string {
	var out []string
	for _, tk := range p.Tasks {
		if slices.Contains(types, tk.Type) {
			out = append(out, tk.ID)
		}
	}
	return out
}

func withStatus(src, status string) string {
	return strings.Replace(src, "status: active", "status: "+status, 1)
}

func TestRetirementTasks(t *testing.T) {
	t.Parallel()
	k := "knowledge/ops/cost/"
	hub := "\n\n[[ops-hub-anchor]]"
	inst := miniInstance(t, "[garden]\nsuperseded_grace_days = 10\naging_days = 60\n", map[string]string{
		k + "ops-hub-anchor.md":                       shard("ops-hub-anchor", "Ops cost anchor", "fact", "2026-01-01", "", "[[ops-expired]] [[ops-expired-deprecated]] [[ops-sup-old]] [[ops-sup-new]] [[ops-draft-old]] [[ops-draft-new]] [[ops-dep-old]] [[ops-undated-sup]] [[ops-bad-expires]]"),
		k + "ops-expired.md":                          shard("ops-expired", "Spot price snapshot", "fact", "2026-01-01", "expires: 2026-11-06\n", "Snapshot."+hub),
		k + "ops-expired-deprecated.md":               withStatus(shard("ops-expired-deprecated", "Old reserved pricing", "fact", "2026-01-01", "expires: 2026-01-31\n", "Old."+hub), "deprecated"),
		k + "ops-sup-old.md":                          withStatus(shard("ops-sup-old", "Billing export v1", "fact", "2026-10-27", "superseded_by: ops-hub-anchor\n", "v1."+hub), "superseded"),
		k + "ops-sup-new.md":                          withStatus(shard("ops-sup-new", "Billing export v2", "fact", "2026-10-28", "superseded_by: ops-hub-anchor\n", "v2."+hub), "superseded"),
		k + "ops-draft-old.md":                        withStatus(shard("ops-draft-old", "Savings plan notes", "fact", "2026-09-07", "", "Draft."+hub), "draft"),
		k + "ops-draft-new.md":                        withStatus(shard("ops-draft-new", "Budget alert notes", "fact", "2026-09-08", "", "Draft."+hub), "draft"),
		k + "ops-dep-old.md":                          withStatus(shard("ops-dep-old", "Manual tagging of resources", "fact", "2026-01-01", "", "Old."+hub), "deprecated"),
		k + "ops-undated-sup.md":                      withStatus(strings.Replace(shard("ops-undated-sup", "Undated superseded", "fact", "2026-01-01", "superseded_by: ops-hub-anchor\n", "x"+hub), "updated: 2026-01-01", "updated: someday", 1), "superseded"),
		k + "ops-bad-expires.md":                      shard("ops-bad-expires", "Malformed expiry", "fact", "2026-01-01", "expires: next year\n", "x"+hub),
		"knowledge/_archive/ops/cost/ops-archived.md": shard("ops-archived", "Archived snapshot", "fact", "2026-01-01", "expires: 2026-01-01\n", "x"),
	})
	p := planOf(t, inst)
	got := taskIDs(p, ArchiveExpired, ArchiveSuperseded, AgingDraft, AgingDeprecated)
	want := []string{
		"archive-expired:ops-expired", "archive-expired:ops-expired-deprecated",
		"archive-superseded:ops-sup-old", "aging-draft:ops-draft-old", "aging-deprecated:ops-dep-old",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("retirement tasks:\n got %v\nwant %v", got, want)
	}
	for _, tk := range p.Tasks {
		if tk.Class == "" {
			t.Errorf("%s has no class", tk.ID)
		}
		switch tk.Type {
		case AgingDraft, AgingDeprecated:
			if !tk.Escalate || tk.Risk != Question || tk.Class != ClassRetirement {
				t.Errorf("%s must be a retirement question: %+v", tk.ID, tk)
			}
		case ArchiveExpired, ArchiveSuperseded:
			if tk.Escalate || tk.Risk != Low || !strings.HasPrefix(tk.SuggestedAction, "`strata archive "+tk.Targets[0]+"`") {
				t.Errorf("%s must be an autonomous archive: %+v", tk.ID, tk)
			}
		}
	}
	if p.Classes[ClassRetirement] != 5 {
		t.Errorf("classes: %v", p.Classes)
	}
}

func TestArchiveExpiredUserStated(t *testing.T) {
	t.Parallel()
	src := shard("price-note", "The plan costs 9 dollars", "fact", "2026-01-01", "expires: 2026-06-30\n", "Priced.\n\n[[price-anchor]]")
	src = strings.Replace(strings.Replace(src, "trust: observed", "trust: user-stated", 1), "kind: file, ref: \"README.md\"", "kind: user, ref: \"owner\"", 1)
	inst := miniInstance(t, "", map[string]string{
		"knowledge/ops/price/price-note.md":   src,
		"knowledge/ops/price/price-anchor.md": shard("price-anchor", "Pricing anchor", "fact", "2026-01-01", "", "[[price-note]]"),
	})
	p := planOf(t, inst)
	var tk *Task
	for i := range p.Tasks {
		if p.Tasks[i].Type == ArchiveExpired {
			tk = &p.Tasks[i]
		}
	}
	if tk == nil || tk.Escalate || tk.Evidence["trust"] != trustUserStated || !strings.Contains(tk.SuggestedAction, "list it in the digest (D-037)") {
		t.Fatalf("user-stated expired shard: %+v", tk)
	}
}

func TestEveryTaskTypeHasAClass(t *testing.T) {
	t.Parallel()
	for _, typ := range TaskTypes {
		if !slices.Contains(Classes, ClassOf(typ)) {
			t.Errorf("%s has class %q", typ, ClassOf(typ))
		}
	}
	for _, typ := range []string{FileInbox, FixOrphan, SplitOversize} {
		if ClassOf(typ) != ClassLapse {
			t.Errorf("%s must be a lapse (D-038)", typ)
		}
	}
}

// fix-orphan and link/orphan agree on what an orphan is: inbox items,
// questions, hubs and supersedes do not make a shard reachable; `shards:`
// lists do.
func TestOrphansMatchLinkOrphan(t *testing.T) {
	t.Parallel()
	root := testutil.CopyFixture(t, "instance-basic")
	testutil.WriteFile(t, root, ".strata/config.toml", "[engine]\nmin_version = \"0.1.0\"\n[garden]\norphan_min_age_days = 0\n")
	inst, err := config.Open(root, "")
	if err != nil {
		t.Fatal(err)
	}
	p := planOf(t, inst)
	var garden []string
	for _, tk := range p.Tasks {
		if tk.Type == FixOrphan {
			garden = append(garden, tk.Targets[0])
		}
	}
	rep, err := lint.Run(inst, lint.Options{Paths: []string{"knowledge", ".claude", "projects"}, Stage: lint.StageCI})
	if err != nil {
		t.Fatal(err)
	}
	var lintIDs []string
	for _, f := range rep.Findings {
		if f.Rule == lint.RuleOrphan {
			lintIDs = append(lintIDs, strings.TrimSuffix(f.File[strings.LastIndex(f.File, "/")+1:], ".md"))
		}
	}
	slices.Sort(garden)
	slices.Sort(lintIDs)
	if len(garden) == 0 || !slices.Equal(garden, lintIDs) {
		t.Fatalf("fix-orphan %v\nlink/orphan %v", garden, lintIDs)
	}
	if !slices.Contains(garden, "coverage-floor") {
		t.Error("a shard linked only from a question is an orphan")
	}
	if slices.Contains(garden, "hanging-test-diagnosis") || slices.Contains(garden, "image-tagging") {
		t.Error("a shard named by a playbook's or a script's shards: is reachable")
	}
}

// Frontmatter `shards:` lists of playbooks, project.md files and script
// manifests are intentional inbound links for fix-orphan and link/orphan
// alike; supersedes/superseded_by, a plan's `shards:` and archived sources are
// not (corpus.Reach).
func TestShardRefsRescueOrphans(t *testing.T) {
	t.Parallel()
	ref := func(id, extra string) string { return shard(id, "Shard "+id, "fact", "2026-01-01", extra, "x") }
	files := map[string]string{
		"knowledge/ops/x/by-playbook.md":   ref("by-playbook", ""),
		"knowledge/ops/x/by-project.md":    ref("by-project", ""),
		"knowledge/ops/x/by-script.md":     ref("by-script", ""),
		"knowledge/ops/x/by-alias.md":      ref("by-alias", "aliases: [the-alias]\n"),
		"knowledge/ops/x/old-claim.md":     ref("old-claim", "superseded_by: new-claim\n"),
		"knowledge/ops/x/new-claim.md":     ref("new-claim", "supersedes: [old-claim]\n"),
		"knowledge/ops/x/by-plan.md":       ref("by-plan", ""),
		"knowledge/ops/x/by-archived.md":   ref("by-archived", ""),
		"knowledge/ops/x/by-deprecated.md": ref("by-deprecated", ""),
		".claude/skills/runbook/SKILL.md":  "---\nname: runbook\ndescription: A runbook.\ntags: [ops]\nshards: [by-playbook]\n---\n# Runbook\n",
		"projects/p1/project.md":           "---\nid: p1\ntitle: P1\nstatus: active\ngoal: g\ncreated: 2026-01-01\nupdated: 2026-01-01\nshards: [by-project]\n---\nBody.\n",
		"projects/p1/plan.md":              "---\nshards: [by-plan]\n---\n# Plan\n",
		"projects/_archive/p0/project.md":  "---\nid: p0\ntitle: P0\nstatus: closed\ngoal: g\ncreated: 2026-01-01\nupdated: 2026-01-01\nshards: [by-archived]\n---\nBody.\n",
		"scripts/ops/tool/script.yaml":     "id: tool\nsummary: A tool.\nstatus: active\nshards: [by-script, the-alias]\n",
		"scripts/ops/old/script.yaml":      "id: old\nsummary: Old tool.\nstatus: deprecated\nshards: [by-deprecated]\n",
	}
	inst := miniInstance(t, "[garden]\norphan_min_age_days = 0\n", files)
	var garden []string
	for _, tk := range planOf(t, inst).Tasks {
		if tk.Type == FixOrphan {
			garden = append(garden, tk.Targets[0])
		}
	}
	rep, err := lint.Run(inst, lint.Options{Stage: lint.StageCI})
	if err != nil {
		t.Fatal(err)
	}
	var lintIDs []string
	for _, f := range rep.Findings {
		if f.Rule == lint.RuleOrphan {
			lintIDs = append(lintIDs, strings.TrimSuffix(f.File[strings.LastIndex(f.File, "/")+1:], ".md"))
		}
	}
	slices.Sort(garden)
	slices.Sort(lintIDs)
	// A deprecated script still names the shard it implements: only archived
	// sources stop counting.
	want := []string{"by-archived", "by-plan", "new-claim", "old-claim"}
	if !slices.Equal(garden, want) || !slices.Equal(lintIDs, want) {
		t.Fatalf("fix-orphan %v\nlink/orphan %v\nwant %v", garden, lintIDs, want)
	}
}

// D-033's age gate holds only for shards older than the write-time cutover.
func TestOrphanAgeGateOnlyForLegacy(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"knowledge/ops/x/ops-young-legacy.md": shard("ops-young-legacy", "Young legacy shard", "fact", "2026-10-20", "", "x"),
		"knowledge/ops/x/ops-young-new.md":    shard("ops-young-new", "Young write-time shard", "fact", "2026-11-05", "", "x"),
		"knowledge/ops/x/ops-old.md":          shard("ops-old", "Old legacy shard", "fact", "2026-01-01", "", "x"),
	}
	for _, tc := range []struct {
		cfg  string
		want []string
	}{
		{"", []string{"fix-orphan:ops-old"}},
		{"[garden]\nwrite_time_since = \"2026-11-01\"\n", []string{"fix-orphan:ops-old", "fix-orphan:ops-young-new"}},
	} {
		p := planOf(t, miniInstance(t, tc.cfg, files))
		if got := taskIDs(p, FixOrphan); !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %v want %v", tc.cfg, got, tc.want)
		}
		for _, tk := range p.Tasks {
			if tk.Type == FixOrphan && (tk.Targets[0] == "ops-old") != (tk.Evidence["legacy"] == true) {
				t.Errorf("%q: legacy evidence %v", tc.cfg, tk.Evidence)
			}
		}
	}
}

// The only live public shard is not an orphan for fix-orphan or link/orphan
// (corpus.SoleShardExempt): private, archived and deprecated shards do not
// end the exemption; a second live public shard ends it for both.
func TestSoleShardAgreement(t *testing.T) {
	t.Parallel()
	base := map[string]string{
		"knowledge/ops/x/first.md":         shard("first", "First shard", "fact", "2026-01-01", "", "x"),
		"knowledge/_private/secret.md":     shard("secret", "Secret shard", "fact", "2026-01-01", "", "x"),
		"knowledge/_archive/ops/x/gone.md": shard("gone", "Gone shard", "fact", "2026-01-01", "", "x"),
		"knowledge/ops/x/old.md":           withStatus(shard("old", "Old shard", "fact", "2026-01-01", "", "x"), "deprecated"),
	}
	for _, tc := range []struct {
		name  string
		extra map[string]string
		want  []string
	}{
		{"sole", nil, nil},
		{"two", map[string]string{"knowledge/ops/x/second.md": shard("second", "Second shard", "fact", "2026-01-01", "", "y")}, []string{"first", "second"}},
	} {
		files := map[string]string{}
		for p, c := range base {
			files[p] = c
		}
		for p, c := range tc.extra {
			files[p] = c
		}
		inst := miniInstance(t, "[garden]\norphan_min_age_days = 0\n", files)
		var garden []string
		for _, tk := range planOf(t, inst).Tasks {
			if tk.Type == FixOrphan {
				garden = append(garden, tk.Targets[0])
			}
		}
		rep, err := lint.Run(inst, lint.Options{Stage: lint.StageCI})
		if err != nil {
			t.Fatal(err)
		}
		var lintIDs []string
		for _, f := range rep.Findings {
			if f.Rule == lint.RuleOrphan {
				lintIDs = append(lintIDs, strings.TrimSuffix(f.File[strings.LastIndex(f.File, "/")+1:], ".md"))
			}
		}
		slices.Sort(garden)
		slices.Sort(lintIDs)
		if !slices.Equal(garden, tc.want) || !slices.Equal(lintIDs, tc.want) {
			t.Errorf("%s: fix-orphan %v, link/orphan %v, want %v", tc.name, garden, lintIDs, tc.want)
		}
	}
}

// distill-project skips a done project whose `shards:` list resolves in
// full, by id or alias and in either tier; an empty list or an unresolved
// entry keeps the task.
func TestDistillProjectSkipsDistilled(t *testing.T) {
	t.Parallel()
	proj := func(id, shards string) string {
		return "---\nid: " + id + "\ntitle: " + id + "\nstatus: done\ncreated: 2026-01-01\nupdated: 2026-01-01\nshards: " + shards + "\n---\nBody.\n"
	}
	files := map[string]string{
		"knowledge/ops/x/learned.md":   shard("learned", "Learned thing", "fact", "2026-01-01", "aliases: [the-lesson]\n", "x"),
		"knowledge/_private/secret.md": shard("secret", "Secret thing", "fact", "2026-01-01", "", "x"),
		"projects/by-id/project.md":    proj("by-id", "[learned]"),
		"projects/by-alias/project.md": proj("by-alias", "[the-lesson, secret]"),
		"projects/empty/project.md":    proj("empty", "[]"),
		"projects/partial/project.md":  proj("partial", "[learned, missing]"),
	}
	inst := miniInstance(t, "", files)
	var got []string
	for _, tk := range planOf(t, inst).Tasks {
		if tk.Type == DistillProject {
			got = append(got, tk.Targets[0])
		}
	}
	slices.Sort(got)
	want := []string{"project:empty", "project:partial"}
	if !slices.Equal(got, want) {
		t.Fatalf("distill-project %v, want %v", got, want)
	}
}
