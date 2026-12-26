package garden

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

var today = time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)

func now() time.Time { return today }

func shard(id, title, typ, created, extra, body string) string {
	return fmt.Sprintf("---\nid: %s\ntitle: %s\nsummary: %s.\ntype: %s\ntags: [garden]\nstatus: active\ntrust: observed\ncreated: %s\nupdated: %s\nsources:\n  - { kind: file, ref: \"README.md\", at: %s }\n%s---\n%s\n",
		id, title, title, typ, created, created, created, extra, body)
}

func tel(t *testing.T, root, month string, lines ...string) {
	t.Helper()
	testutil.WriteFile(t, root, ".strata/telemetry/"+month+".jsonl", strings.Join(lines, "\n")+"\n")
}

func ev(ts, session, name, fields string) string {
	return fmt.Sprintf(`{"ts":%q,"v":1,"session":%q,"event":%q,%s}`, ts+"T10:00:00Z", session, name, fields)
}

// seeded copies instance-basic and adds one trigger per task type.
func seeded(t *testing.T) *config.Instance {
	t.Helper()
	root := testutil.CopyFixture(t, "instance-basic")
	k := "knowledge/"
	// reverify-drift: every fixture shard cites README.md; dated mid-2025 it
	// postdates only k8s-old-ingress's source (the temp dir is not a git
	// repo, so the mtime decides).
	readme := testutil.WriteFile(t, root, "README.md", "Fixture instance.\n")
	mid2025 := time.Date(2025, 6, 1, 12, 0, 0, 0, time.Local)
	if err := os.Chtimes(readme, mid2025, mid2025); err != nil {
		t.Fatal(err)
	}
	// merge-duplicates: near-identical title and body to postgres-connection-pool.
	testutil.WriteFile(t, root, k+"database/postgres/pg-connection-pool-size.md", shard("pg-connection-pool-size", "The app uses a pool of 20 connections", "fact", "2026-06-01", "",
		"Every app instance opens a `psycopg_pool.ConnectionPool` with `max_size=20` and a non-daemon maintenance thread.\n\n## See also\n- [[postgres-connection-pool]]"))
	// split-oversize.
	testutil.WriteFile(t, root, k+"testing/pytest/pytest-everything.md", shard("pytest-everything", "Everything about pytest", "reference", "2026-06-01", "",
		strings.Repeat("A long line about pytest configuration and fixtures.\n", 130)+"\n[[pytest-markers-registered]]"))
	// archive-cold: created long ago, never searched, nothing links to it.
	testutil.WriteFile(t, root, k+"infra/k8s/k8s-old-ingress.md", shard("k8s-old-ingress", "Old ingress controller notes", "reference", "2025-01-10", "", "The previous ingress controller used annotations."))
	// fix-broken-link (repairable typo) and ambiguous broken link.
	testutil.WriteFile(t, root, k+"api/http/api-retries.md", shard("api-retries", "API clients retry idempotent requests", "standard", "2026-06-01", "",
		"## Rule\nRetry idempotent requests.\n## Rationale\nSee [[postgres-connection-pol]] and [[no-such-document-anywhere]].\n## Enforcement\nnone yet"))
	// resolve-conflict: same applies_to, one negated.
	testutil.WriteFile(t, root, k+"database/postgres/pg-pool-reuse.md", shard("pg-pool-reuse", "Reuse the database connection pool in workers", "standard", "2026-06-01", "applies_to: [\"app/worker.py\"]\n", "## Rule\nShare it.\n## Rationale\nCost.\n## Enforcement\nreview"))
	testutil.WriteFile(t, root, k+"database/postgres/pg-pool-per-worker.md", shard("pg-pool-per-worker", "Never reuse the database connection pool in workers", "gotcha", "2026-06-01", "applies_to: [\"app/worker.py\"]\n", "## Symptom\nx\n## Cause\ny\n## Fix\nz\n\n[[pg-pool-reuse]]"))
	// Retirement: past expires (user-stated: archived all the same, D-037),
	// superseded beyond the grace period, a draft and a deprecation aging
	// past aging_days; and their recent twins, which raise nothing.
	userStated := func(src string) string {
		return strings.Replace(strings.Replace(src, "trust: observed", "trust: user-stated", 1), "kind: file, ref: \"README.md\"", "kind: user, ref: \"owner\"", 1)
	}
	status := func(src, st string) string { return strings.Replace(src, "status: active", "status: "+st, 1) }
	testutil.WriteFile(t, root, k+"infra/k8s/k8s-node-price.md", userStated(shard("k8s-node-price", "A node costs 40 dollars a month", "fact", "2026-06-01", "expires: 2026-10-31\n", "Priced in June.\n\n[[k8s-node-quota]]")))
	testutil.WriteFile(t, root, k+"infra/k8s/k8s-node-quota.md", shard("k8s-node-quota", "The cluster quota is 12 nodes", "fact", "2026-06-01", "expires: 2026-11-07\n", "Valid through today.\n\n[[k8s-node-price]]"))
	testutil.WriteFile(t, root, k+"infra/k8s/k8s-ingress-v1.md", status(shard("k8s-ingress-v1", "Ingress v1 annotations", "reference", "2026-09-01", "superseded_by: k8s-old-ingress\n", "Old.\n\n[[k8s-node-price]]"), "superseded"))
	testutil.WriteFile(t, root, k+"infra/k8s/k8s-ingress-v2.md", status(shard("k8s-ingress-v2", "Ingress v2 annotations", "reference", "2026-10-20", "superseded_by: k8s-old-ingress\n", "Recent.\n\n[[k8s-node-price]]"), "superseded"))
	testutil.WriteFile(t, root, k+"infra/k8s/k8s-autoscaler-draft.md", status(shard("k8s-autoscaler-draft", "Cluster autoscaler tuning notes", "howto", "2026-06-01", "", "1. Tune it.\n\n[[k8s-node-price]]"), "draft"))
	testutil.WriteFile(t, root, k+"infra/k8s/k8s-psp-policy.md", status(shard("k8s-psp-policy", "Pod security policies guard pods", "standard", "2026-07-01", "", "## Rule\nUse PSP.\n## Rationale\nOld.\n## Enforcement\nnone yet\n\n[[k8s-node-price]]"), "deprecated"))
	// apply-answer.
	q := root + "/knowledge/_questions/q-20261103-coverage-floor.md"
	raw, _ := os.ReadFile(q)
	testutil.WriteFile(t, root, k+"_questions/q-20261103-coverage-floor.md", strings.Replace(string(raw), "status: open", "status: answered\nanswered: 2026-11-05", 1))
	// distill-project (done) and stale-project (no activity for months).
	testutil.WriteFile(t, root, "projects/old-migration/project.md", "---\nid: old-migration\ntitle: Old migration\nstatus: done\ncreated: 2026-05-01\nupdated: 2026-06-01\ntags: []\nshards: []\ntrack: []\n---\nDone.\n")
	testutil.WriteFile(t, root, "projects/old-migration/log.md", "## 2026-06-01 10:00 · s:aaaa\n- worked: migrated\n")
	// A done project distilled at close (its shards: resolve) gets no
	// distill-project; one with an unresolved entry keeps it.
	testutil.WriteFile(t, root, "projects/distilled/project.md", "---\nid: distilled\ntitle: Distilled\nstatus: done\ncreated: 2026-05-01\nupdated: 2026-06-01\ntags: []\nshards: [k8s-node-price]\ntrack: []\n---\nDone.\n")
	testutil.WriteFile(t, root, "projects/half-distilled/project.md", "---\nid: half-distilled\ntitle: Half distilled\nstatus: done\ncreated: 2026-05-01\nupdated: 2026-06-01\ntags: []\nshards: [k8s-node-price, no-such-shard]\ntrack: []\n---\nDone.\n")
	testutil.WriteFile(t, root, "projects/dormant/project.md", "---\nid: dormant\ntitle: Dormant work\nstatus: active\ncreated: 2026-05-01\nupdated: 2026-06-01\ntags: []\nshards: []\ntrack: []\n---\nIdle.\n")
	testutil.WriteFile(t, root, "projects/dormant/log.md", "## 2026-06-01 10:00 · s:bbbb\n- tried: something\n")
	// deprecated-script-removal.
	m := root + "/scripts/database/check-migrations/script.yaml"
	raw, _ = os.ReadFile(m)
	testutil.WriteFile(t, root, "scripts/database/check-migrations/script.yaml", strings.Replace(string(raw), "status: active", "status: deprecated\nreplaced_by: check-deploy-config", 1))
	// Telemetry: coverage back to April (cold/deprecated windows), gaps,
	// a resolved gap (bench-grow), a repeated command (scriptify), and
	// co-accessed shards (playbook promotion).
	tel(t, root, "2026-04", ev("2026-04-01", "s0", "search", `"query":"anything","zero":false,"top_ids":["postgres-connection-pool"]`))
	var nov []string
	for i, s := range []string{"s1", "s2", "s3"} {
		d := fmt.Sprintf("2026-11-0%d", i+1)
		nov = append(nov,
			ev(d, s, "search", `"query":"Kafka consumer lag","zero":true,"top_ids":[]`),
			ev(d, s, "bash", `"first_token":"docker","normalized_hash":"00000000000000aa","length":40`),
			ev(d, s, "bash", `"first_token":"docker","normalized_hash":"00000000000000aa","length":44`),
			ev(d, s, "bash", `"first_token":"docker","normalized_hash":"00000000000000aa","length":40`),
			ev(d, s, "bash", `"first_token":"docker","normalized_hash":"00000000000000aa","length":40`),
			ev(d, s, "show", `"ids":["jwt-clock-skew","auth-token-storage","oauth-scopes-glossary"]`))
	}
	nov = append(nov,
		ev("2026-10-20", "s4", "search", `"query":"helm rollback","zero":true,"top_ids":[]`),
		ev("2026-10-21", "s5", "search", `"query":"helm rollback","zero":true,"top_ids":[]`),
		ev("2026-11-04", "s6", "search", `"query":"helm rollback","zero":false,"top_ids":["helm-values-layering"]`),
		// review-flag: two readers flag one shard; another shard's flag was resolved since.
		ev("2026-11-05", "s7", "flag", `"id":"jwt-clock-skew","kind":"unclear","why":"says both 30 s and 60 s of leeway"`),
		ev("2026-11-06", "s8", "flag", `"id":"jwt-clock-skew","kind":"stale","why":"cites the library we replaced in March"`),
		ev("2026-11-05", "s7", "flag", `"id":"helm-values-layering","kind":"contradicts","why":"order differs from the deploy runbook"`),
		ev("2026-11-07", "s9", "flag", `"id":"helm-values-layering","kind":"resolved","why":"runbook corrected"`))
	tel(t, root, "2026-11", nov...)
	inst, err := config.Open(root, "")
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

func TestPlanGoldenEveryTaskType(t *testing.T) {
	t.Parallel()
	inst := seeded(t)
	// The first run builds the index (a fix); compare the steady state.
	if _, err := Run(context.Background(), inst, Options{Now: now, Plan: true}); err != nil {
		t.Fatal(err)
	}
	p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range TaskTypes {
		if typ == InstanceCheck {
			continue // runs only when the plan is written with fixes applied (checks_test.go)
		}
		if p.Counts[typ] == 0 {
			t.Errorf("no %s task", typ)
		}
	}
	raw, err := os.ReadFile(inst.Path(PlanFile))
	if err != nil {
		t.Fatal(err)
	}
	testutil.Golden(t, filepath.Join("testdata", "plan.golden.json"), raw)
	// Deterministic: a second run yields the same plan.
	if _, err := Run(context.Background(), inst, Options{Now: now, Plan: true}); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(inst.Path(PlanFile))
	if !bytes.Equal(again, raw) {
		t.Fatal("plan not deterministic")
	}
}

func TestApplyFixesIdempotent(t *testing.T) {
	t.Parallel()
	inst := seeded(t)
	testutil.WriteFile(t, inst.Root, "knowledge/api/http/api-messy.md", "---\ntitle: Messy frontmatter order\nid: api-messy\nsummary: Keys out of order.\ntype: fact\ntags: [API, api]\nstatus: active\ntrust: observed\ncreated: 2026-06-01\nupdated: 2026-06-01\nsources:\n  - { kind: file, ref: \"README.md\", at: 2026-06-01 }\n---\nBody.   \n\nSee [[pg-pool]].\n")
	testutil.WriteFile(t, inst.Root, ".strata/gates.toml", "[[gate]]\nid = \"x\"\ncmd = [\"true\"]\nstages = [\"ci\"]\nbaseline = \".strata/baselines/x.json\"\n")
	bl := testutil.WriteFile(t, inst.Root, ".strata/baselines/x.json", "{\"gate\":\"x\",\"entries\":[]}\n")
	old := today.Add(-20 * 24 * time.Hour)
	if err := os.Chtimes(bl, old, old); err != nil {
		t.Fatal(err)
	}
	p, err := Run(context.Background(), inst, Options{Now: now, Apply: true, Plan: true})
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]Fix{}
	for _, f := range p.Fixes {
		kinds[f.Kind] = f
	}
	for _, want := range []string{"hubs", "catalogs", "normalize", "baselines", "links", "telemetry"} {
		if _, ok := kinds[want]; !ok {
			t.Errorf("missing fix %s: %+v", want, p.Fixes)
		}
	}
	body, _ := os.ReadFile(inst.Path("knowledge/api/http/api-retries.md"))
	if !strings.Contains(string(body), "[[postgres-connection-pool]]") || !strings.Contains(string(body), "[[no-such-document-anywhere]]") {
		t.Fatalf("link repair:\n%s", body)
	}
	messy, _ := os.ReadFile(inst.Path("knowledge/api/http/api-messy.md"))
	if !strings.HasPrefix(string(messy), "---\nid: api-messy\n") || !strings.Contains(string(messy), "[[postgres-connection-pool]]") {
		t.Fatalf("normalize:\n%s", messy)
	}
	if _, err := os.Stat(bl); !os.IsNotExist(err) {
		t.Fatal("empty baseline kept")
	}
	again, err := Run(context.Background(), inst, Options{Now: now, Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range again.Fixes {
		if f.Kind != "index" {
			t.Errorf("second run changed something: %+v", f)
		}
	}
}

func TestLockedAndEscalate(t *testing.T) {
	t.Parallel()
	inst := seeded(t)
	lock, err := fsutil.TryLock(inst.Path(LockFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), inst, Options{Now: now, Apply: true}); fail.CodeOf(err) != fail.Locked {
		t.Fatalf("want locked, got %v", err)
	}
	_ = lock.Unlock()
	inst.Config.Garden.Escalate = []string{FixOrphan}
	p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(p.Tasks, func(x Task) bool { return x.Type == FixOrphan })
	if i < 0 || !p.Tasks[i].Escalate || p.Tasks[i].Risk != Question {
		t.Fatalf("escalate: %+v", p.Tasks[i])
	}
	var decoded Plan
	b, _ := json.Marshal(p)
	if json.Unmarshal(b, &decoded) != nil || decoded.V != 1 {
		t.Fatal("plan json")
	}
}

func TestPrivateTierNeverRead(t *testing.T) {
	t.Parallel()
	inst := seeded(t)
	testutil.WriteFile(t, inst.Root, "knowledge/_private/secret-orphan.md", shard("secret-orphan", "Private client notes", "fact", "2026-06-01", "", "client stuff"))
	p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), "secret-orphan") {
		t.Fatal("plan mentions a private shard")
	}
}

func TestFullPassKeepsNoHooks(t *testing.T) {
	t.Parallel()
	for _, wire := range []bool{true, false} {
		inst := seeded(t)
		if err := os.RemoveAll(inst.Path(".claude", "settings.json")); err != nil {
			t.Fatal(err)
		}
		inst.Config.Hooks.Wire = wire
		if _, err := Run(context.Background(), inst, Options{Now: now, Apply: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(inst.Path(".claude", "settings.json")); (err == nil) != wire {
			t.Errorf("wire = %v: settings.json stat: %v", wire, err)
		}
	}
}

func TestIncrementalAuto(t *testing.T) {
	t.Parallel()
	inst := seeded(t)
	rel := "knowledge/api/http/api-trailing.md"
	testutil.WriteFile(t, inst.Root, rel, shard("api-trailing", "Trailing whitespace example", "fact", "2026-06-01", "", "Body with trailing spaces.   "))
	testutil.WriteFile(t, inst.Root, "projects/ci-flake/project.md", strings.Replace(string(must(os.ReadFile(inst.Path("projects/ci-flake/project.md")))), "track: []", "track: [\"notes/**\"]", 1))
	p, err := Run(context.Background(), inst, Options{Now: now, Apply: true, Changed: []string{rel, "projects/ci-flake/project.md", "scripts/infra/check-deploy-config/script.yaml", "knowledge/_private/x.md"}})
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	for _, f := range p.Fixes {
		kinds[f.Kind] = true
	}
	for _, want := range []string{"normalize", "hubs", "catalogs", "gitignore"} {
		if !kinds[want] {
			t.Errorf("missing %s in %+v", want, p.Fixes)
		}
	}
	if kinds["baselines"] || kinds["telemetry"] {
		t.Errorf("incremental ran full-pass fixes: %+v", p.Fixes)
	}
	if b := must(os.ReadFile(inst.Path(rel))); strings.Contains(string(b), "spaces.   ") {
		t.Fatal("not normalized")
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestOrphanMinAge(t *testing.T) {
	t.Parallel()
	inst := seeded(t)
	k := "knowledge/"
	// today is 2026-11-07: one unlinked shard 6 days old, one 60 days old.
	testutil.WriteFile(t, inst.Root, k+"infra/k8s/k8s-fresh-note.md", shard("k8s-fresh-note", "Fresh cluster note", "fact", "2026-11-01", "", "Brand new and not linked yet."))
	testutil.WriteFile(t, inst.Root, k+"infra/k8s/k8s-aged-note.md", shard("k8s-aged-note", "Aged cluster note", "fact", "2026-09-08", "", "Old enough to be linked by now."))
	orphan := func(p *Plan, id string) bool {
		return slices.ContainsFunc(p.Tasks, func(x Task) bool { return x.Type == FixOrphan && slices.Contains(x.Targets, id) })
	}
	for _, tc := range []struct {
		minAge      int
		fresh, aged bool
	}{
		{minAge: 30, fresh: false, aged: true},
		{minAge: 0, fresh: true, aged: true},
		{minAge: 90, fresh: false, aged: false},
	} {
		inst.Config.Garden.OrphanMinAgeDays = tc.minAge
		p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
		if err != nil {
			t.Fatal(err)
		}
		if got := orphan(p, "k8s-fresh-note"); got != tc.fresh {
			t.Errorf("min age %d: fresh orphan = %v, want %v", tc.minAge, got, tc.fresh)
		}
		if got := orphan(p, "k8s-aged-note"); got != tc.aged {
			t.Errorf("min age %d: aged orphan = %v, want %v", tc.minAge, got, tc.aged)
		}
	}
}

func TestConflictCompatibleWith(t *testing.T) {
	t.Parallel()
	inst := seeded(t)
	conflicts := func() int {
		t.Helper()
		p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
		if err != nil {
			t.Fatal(err)
		}
		return p.Counts[ResolveConflict]
	}
	if conflicts() == 0 {
		t.Fatal("seeded contradiction not detected")
	}
	// Recording the review on either side resolves the pair for good.
	f := filepath.Join(inst.Root, "knowledge", "database", "postgres", "pg-pool-per-worker.md")
	raw, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, inst.Root, "knowledge/database/postgres/pg-pool-per-worker.md",
		strings.Replace(string(raw), "applies_to:", "compatible_with: [pg-pool-reuse]\napplies_to:", 1))
	if n := conflicts(); n != 0 {
		t.Fatalf("compatible_with did not resolve the pair: %d conflict tasks", n)
	}
}

// TestDuplicatesDistinctFrom: a pair recorded in distinct_from on either side
// is a reviewed non-duplicate and never becomes a merge task again.
func TestDuplicatesDistinctFrom(t *testing.T) {
	t.Parallel()
	inst := seeded(t)
	merges := func() []string {
		t.Helper()
		p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, task := range p.Tasks {
			if task.Type == MergeDuplicates {
				ids = append(ids, task.ID)
			}
		}
		return ids
	}
	const pair = MergeDuplicates + ":pg-connection-pool-size+postgres-connection-pool"
	if !slices.Contains(merges(), pair) {
		t.Fatalf("seeded duplicate not detected: %v", merges())
	}
	const rel = "knowledge/database/postgres/pg-connection-pool-size.md"
	raw, err := os.ReadFile(filepath.Join(inst.Root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, inst.Root, rel, strings.Replace(string(raw), "sources:", "distinct_from: [postgres-connection-pool]\nsources:", 1))
	if got := merges(); slices.Contains(got, pair) {
		t.Fatalf("distinct_from did not resolve the pair: %v", got)
	}
}

// TestLinkDeclinedHidesNoTask: link_declined says only that a pair needs no
// link, so a duplicate or a contradiction in the same pair is still planned.
func TestLinkDeclinedHidesNoTask(t *testing.T) {
	t.Parallel()
	inst := seeded(t)
	pairs := func() []Task {
		t.Helper()
		p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
		if err != nil {
			t.Fatal(err)
		}
		return slices.DeleteFunc(p.Tasks, func(tk Task) bool { return tk.Type != MergeDuplicates && tk.Type != ResolveConflict })
	}
	before := pairs()
	if len(before) < 2 {
		t.Fatalf("seeded duplicate and conflict not planned: %v", before)
	}
	for id, other := range map[string]string{"pg-connection-pool-size": "postgres-connection-pool", "pg-pool-per-worker": "pg-pool-reuse"} {
		rel := "knowledge/database/postgres/" + id + ".md"
		raw, err := os.ReadFile(filepath.Join(inst.Root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		testutil.WriteFile(t, inst.Root, rel, strings.Replace(string(raw), "\nsources:", "\nlink_declined: ["+other+"]\nsources:", 1))
	}
	if after := pairs(); !reflect.DeepEqual(after, before) {
		t.Errorf("tasks changed:\n%v\nwant\n%v", after, before)
	}
}
