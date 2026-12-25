package search

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// departing are the departs_from blocks added to instance-basic shards. The
// `what` texts reuse query words on purpose: they must not move any score.
var departing = map[string]string{
	"infra/deploy/deploy-flow.md":                   "  rollback-procedure: {reason: contract, what: \"no rollback window: deploy fixture teardown pagination jwt\"}\n",
	"database/migrations/migration-rollback.md":     "  rollback-procedure: {reason: legacy, what: migrations roll back before the image}\n  deploy-flow: {reason: contract, what: k8s limits xdist coverage}\n",
	"infra/k8s/k8s-resource-limits.md":              "  deploy-flow: {reason: contract, what: pg pool timeouts flaky retries}\n",
	"testing/pytest/pytest-fixture-teardown.md":     "  test-database-per-worker: {reason: contract, what: hang at exit migration downgrade}\n",
	"database/postgres/postgres-connection-pool.md": "  rollback-procedure: {reason: contract, what: sunset header vacuum}\n",
	"testing/ci/flaky-test-quarantine.md":           "  pytest-fixture-teardown: {reason: contract, what: quarantine instead of teardown}\n",
}

// departsIndex indexes a copy of instance-basic, with the departs_from
// blocks when with is true; dense adds fake-embedder vectors.
func departsIndex(t *testing.T, with, dense bool) *Searcher {
	t.Helper()
	dir := testutil.CopyFixture(t, "instance-basic")
	if with {
		for rel, block := range departing {
			addFrontmatter(t, filepath.Join(dir, "knowledge", rel), "departs_from:\n"+block)
		}
	}
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ix, _, err := index.Open(t.Context(), inst, index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	if !dense {
		return New(ix)
	}
	emb := &testutil.FakeEmbedder{}
	if _, err := ix.SyncVectors(t.Context(), emb, nil); err != nil {
		t.Fatal(err)
	}
	return New(ix).WithEmbedder(emb)
}

// addFrontmatter inserts lines right after a shard's id line.
func addFrontmatter(t *testing.T, p, lines string) {
	t.Helper()
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	stem := strings.TrimSuffix(filepath.Base(p), ".md")
	out := strings.Replace(string(raw), "\nid: "+stem+"\n", "\nid: "+stem+"\n"+lines, 1)
	if out == string(raw) {
		t.Fatalf("%s: no id line", p)
	}
	if err := os.WriteFile(p, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
}

// rankingDump prints every hit's id, score and score breakdown at full
// precision: the departs_from markers are left out, nothing else is.
func rankingDump(t *testing.T, s *Searcher) string {
	t.Helper()
	var b strings.Builder
	for _, q := range []string{
		"tests hang at exit", "fixture teardown", "deploy", "how do we deploy", "rollback", "rollback window", "migration downgrade",
		"pg pool", "k8s limits", "xdist", "jwt", "timeouts", "pagination", "flaky retries", "coverage", "fixtrue", "undo previous",
		"contract", "legacy", "kind:playbook", "tag:pytest -tag:database", "status:any sunset", "sunset header vacuum",
	} {
		parsed, err := Parse(q)
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.Search(t.Context(), Request{Query: parsed, Raw: q, Limit: 10, Explain: true, Scope: Scope{Today: today}})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "# %s total=%d\n", q, res.Total)
		for _, h := range res.Hits {
			fmt.Fprintf(&b, "%s %v raw=%v rank=%v %+v\n", h.ID, h.Score, h.raw, h.rank, *h.Explain)
		}
	}
	return b.String()
}

// Ranking is byte-for-byte identical with and without departs_from, lexical
// and fused with dense: the relation never reaches BM25, the embedding text
// or any ranking feature.
func TestDeparturesDoNotChangeRanking(t *testing.T) {
	t.Parallel()
	for _, dense := range []bool{false, true} {
		without, with := rankingDump(t, departsIndex(t, false, dense)), rankingDump(t, departsIndex(t, true, dense))
		if without != with {
			t.Fatalf("dense=%v: ranking changed\n--- without\n%s\n--- with\n%s", dense, without, with)
		}
		if !strings.Contains(with, "rollback-procedure ") {
			t.Fatalf("dense=%v: dump too thin:\n%s", dense, with)
		}
	}
}

// An edit re-inserts a document at a new rowid. With fuzzy_ranked, a query
// token that misses as a phrase while its words match ("fixture's") used to
// send the typo stage down the unranked path, which then read the first 400
// names in rowid order: adding departs_from to a shard moved it past that
// cut and out of the candidates as a bm25=0 fuzzy hit (know R-47 repro).
// Rankings must not depend on the edit history. That cut is by id now, so
// the test also checks that these queries get no typo candidates at all.
func TestDeparturesEditKeepsRanking(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	testutil.WriteFile(t, dir, ".strata/config.toml", "[engine]\nmin_version = \"0.1.0\"\n[search]\nfuzzy_ranked = true\ndense = \"off\"\n")
	for i := range 450 {
		id := fmt.Sprintf("zz-filler-%03d", i)
		testutil.WriteFile(t, dir, "knowledge/zz/filler/"+id+".md", "---\nid: "+id+"\ntitle: Tearful downtown fixings "+id+"\nsummary: s\ntype: fact\ntags: [zz]\nstatus: active\ntrust: inferred\ncreated: 2026-01-01\nupdated: 2026-01-01\n---\nunrelated words only\n")
	}
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	dump := func() string {
		t.Helper()
		ix, _, err := index.Open(t.Context(), inst, index.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ix.Close() }()
		var b strings.Builder
		for _, q := range []string{"fixture's teardown", "deploy's flow", "rollback's procedure"} {
			parsed, err := Parse(q)
			if err != nil {
				t.Fatal(err)
			}
			res, err := New(ix).Search(t.Context(), Request{Query: parsed, Raw: q, Limit: 40, Explain: true, Scope: Scope{Today: today}})
			if err != nil {
				t.Fatal(err)
			}
			for _, h := range res.Hits {
				if h.Explain.Fuzzy > 0 {
					t.Errorf("%q: %s is a typo candidate, but no word is misspelled", q, h.ID)
				}
				fmt.Fprintf(&b, "%s %v %+v\n", h.ID, h.raw, *h.Explain)
			}
		}
		return b.String()
	}
	before := dump()
	for rel, block := range departing {
		addFrontmatter(t, filepath.Join(dir, "knowledge", rel), "departs_from:\n"+block)
	}
	if after := dump(); after != before {
		t.Fatalf("an edit changed the ranking\n--- before\n%s\n--- after\n%s", before, after)
	}
}

func TestDeparturesMarkHits(t *testing.T) {
	t.Parallel()
	s := departsIndex(t, true, false)
	res := query(t, s, "rollback", 10)
	byID := map[string][]string{}
	for _, h := range res.Hits {
		byID[h.ID] = h.Departures
	}
	if got := byID["rollback-procedure"]; !slices.Equal(got, []string{"deploy-flow", "migration-rollback", "postgres-connection-pool"}) {
		t.Fatalf("rollback-procedure departures: %v (%v)", got, byID)
	}
	if got := byID["migration-rollback"]; got != nil {
		t.Fatalf("a departing shard is not departed from: %v", got)
	}
}

func TestDeparturesSkipRetiredAndPrivateSources(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	addFrontmatter(t, filepath.Join(dir, "knowledge", "infra", "deploy", "deploy-flow.md"), "departs_from: {rollback-procedure: {reason: contract, what: live}}\n")
	dep := filepath.Join(dir, "knowledge", "infra", "k8s", "k8s-resource-limits.md")
	addFrontmatter(t, dep, "departs_from: {rollback-procedure: {reason: contract, what: retired}}\n")
	raw, err := os.ReadFile(dep)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dep, []byte(strings.Replace(string(raw), "status: active", "status: deprecated", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, "knowledge/_private/p/q/secret-exception.md", "---\nid: secret-exception\ntitle: Secret\nsummary: s\ntype: fact\ntags: [x]\nstatus: active\ntrust: inferred\ncreated: 2026-01-01\nupdated: 2026-01-01\ndeparts_from: {rollback-procedure: {reason: contract, what: private}}\n---\nbody\n")
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ix, _, err := index.Open(t.Context(), inst, index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	res, err := New(ix).Show(t.Context(), dir, ShowRequest{IDs: []string{"rollback-procedure"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Docs[0].Departures; len(got) != 1 || got[0] != (Departure{ID: "deploy-flow", Reason: "contract", What: "live"}) {
		t.Fatalf("departures: %+v", got)
	}
}

func TestDeparturesShow(t *testing.T) {
	t.Parallel()
	s := departsIndex(t, true, false)
	root := s.ix.Instance().Root
	show := func(mode ShowMode, ids ...string) []ShownDoc {
		t.Helper()
		res, err := s.Show(t.Context(), root, ShowRequest{IDs: ids, Mode: mode})
		if err != nil {
			t.Fatal(err)
		}
		return res.Docs
	}
	full := show(ShowFull, "rollback-procedure", "pytest-fixture-teardown#fix", "migration-rollback")
	want := DeparturesHeading + "\n" +
		"- deploy-flow (contract): no rollback window: deploy fixture teardown pagination jwt\n" +
		"- migration-rollback (legacy): migrations roll back before the image\n" +
		"- postgres-connection-pool (contract): sunset header vacuum\n"
	if got := full[0].DeparturesSection(); got != want {
		t.Fatalf("section:\n%s", got)
	}
	if strings.Contains(full[0].Content, "Departures") || full[0].DeparturesLine() != "" {
		t.Fatal("derived text must stay out of the content and the compact line out of full mode")
	}
	if len(full) < 3 || full[1].Section == "" || len(full[1].Departures) != 1 || full[1].DeparturesSection() != "" {
		t.Fatalf("a section show adds nothing: %+v", full)
	}
	if full[2].DeparturesSection() != "" || len(full[2].Departures) != 0 {
		t.Fatal("the departing shard itself gets nothing derived")
	}
	for _, mode := range []ShowMode{ShowMeta, ShowBrief} {
		d := show(mode, "rollback-procedure")[0]
		if got := d.DeparturesLine(); got != "departures: 3 (deploy-flow, migration-rollback, postgres-connection-pool)\n" || d.DeparturesSection() != "" {
			t.Fatalf("mode %d: %q", mode, got)
		}
	}
	if d := show(ShowBody, "rollback-procedure")[0]; d.DeparturesLine() != "" || d.DeparturesSection() != "" {
		t.Fatal("body mode adds nothing")
	}
}

func TestListIDs(t *testing.T) {
	t.Parallel()
	if got := ListIDs([]string{"a", "b", "c", "d"}, 2); got != "a, b +2" {
		t.Fatal(got)
	}
	if got := ListIDs([]string{"a", "b"}, 2); got != "a, b" {
		t.Fatal(got)
	}
}

// meta. filters reach into departs_from like any other frontmatter.
func TestDeparturesMetaFilter(t *testing.T) {
	t.Parallel()
	s := departsIndex(t, true, false)
	got := ids(query(t, s, "meta.departs_from.rollback-procedure.reason:contract", 10).Hits)
	slices.Sort(got)
	if !slices.Equal(got, []string{"deploy-flow", "postgres-connection-pool"}) {
		t.Fatalf("reason contract: %v", got)
	}
	if got := ids(query(t, s, "meta.departs_from.rollback-procedure.reason:legacy", 10).Hits); !slices.Equal(got, []string{"migration-rollback"}) {
		t.Fatalf("reason legacy: %v", got)
	}
}
