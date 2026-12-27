package search

import (
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func denseFixture(t *testing.T) *Searcher {
	t.Helper()
	_, ix := openFixture(t)
	emb := &testutil.FakeEmbedder{}
	if _, err := ix.SyncVectors(t.Context(), emb, nil); err != nil {
		t.Fatal(err)
	}
	return New(ix).WithEmbedder(emb)
}

func TestDenseNoOverlapQuery(t *testing.T) {
	t.Parallel()
	s := denseFixture(t)
	lexical := query(t, New(s.ix), "undo previous", 5)
	res := query(t, s, "undo previous", 5)
	if res.Dense == nil || res.Dense.Gate != GateRelaxed || res.Dense.DenseWeight != 1 || res.Dense.K != 5 || res.Dense.Model != "fake" {
		t.Fatalf("dense info: %+v", res.Dense)
	}
	got := ids(res.Hits)
	if !slices.Contains(got[:3], "rollback-procedure") || !slices.Contains(got[:3], "migration-rollback") {
		t.Fatalf("dense did not surface the rollback shards: %v (lexical %v)", got, ids(lexical.Hits))
	}
	if res.Hits[0].Score != 1 || len(res.Hits) != 5 || res.Total < 5 {
		t.Fatalf("scores/limit: %+v total %d", res.Hits[0], res.Total)
	}
}

// A superseded near-duplicate must not ride the dense list next to the
// current shard (R-30, found by know's L-012): status scales the dense
// contribution to the fused score too.
func TestDenseDemotesSuperseded(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	src := filepath.Join(dir, "knowledge", "infra", "deploy", "rollback-procedure.md")
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	twin := strings.Replace(string(b), "id: rollback-procedure", "id: rollback-procedure-v0", 1)
	twin = regexp.MustCompile("(?m)^status: .*$").ReplaceAllString(twin, "status: superseded")
	if !strings.Contains(twin, "status: superseded") {
		twin = strings.Replace(twin, "id: rollback-procedure-v0", "id: rollback-procedure-v0\nstatus: superseded", 1)
	}
	if err := os.WriteFile(filepath.Join(dir, "knowledge", "infra", "deploy", "rollback-procedure-v0.md"), []byte(twin), 0o600); err != nil {
		t.Fatal(err)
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
	emb := &testutil.FakeEmbedder{}
	if _, err := ix.SyncVectors(t.Context(), emb, nil); err != nil {
		t.Fatal(err)
	}
	s := New(ix).WithEmbedder(emb)
	parsed, err := Parse("undo previous")
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Search(t.Context(), Request{Query: parsed, Raw: "undo previous", Limit: 10, Explain: true, Scope: Scope{Today: today}})
	if err != nil {
		t.Fatal(err)
	}
	got := ids(res.Hits)
	cur, old := slices.Index(got, "rollback-procedure"), slices.Index(got, "rollback-procedure-v0")
	if cur < 0 || cur > 2 || old < cur {
		t.Fatalf("superseded twin not demoted: current at %d, twin at %d (%v)", cur, old, got)
	}
	e := res.Hits[old].Explain
	if want := 1/float64(rrfK+e.LexRank) + 0.3/float64(rrfK+e.DenseRank); math.Abs(e.Fused-want) > 1e-4 {
		t.Fatalf("superseded twin: fused %.4f, want %.4f (dense term × status 0.3)", e.Fused, want)
	}
}

func TestDenseStrictGateAndExplain(t *testing.T) {
	t.Parallel()
	s := denseFixture(t)
	parsed, err := Parse("rollback procedure")
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Search(t.Context(), Request{Query: parsed, Raw: "rollback procedure", Limit: 10, Explain: true, Scope: Scope{Today: today}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Dense == nil || res.Dense.Gate != GateStrict || res.Dense.DenseWeight != 1 || res.Dense.Lexical == 0 {
		t.Fatalf("dense info: %+v", res.Dense)
	}
	top := res.Hits[0]
	if top.ID != "rollback-procedure" || top.Explain == nil || top.Explain.LexRank != 1 || top.Explain.DenseRank == 0 || top.Explain.Cosine <= 0 || top.Explain.Fused <= 0 {
		t.Fatalf("top hit: %+v %+v", top, top.Explain)
	}
	var denseOnly bool
	for _, h := range res.Hits {
		if h.Explain.LexRank == 0 && h.Explain.DenseRank > 0 {
			denseOnly = true
		}
	}
	if !denseOnly {
		t.Fatal("no dense-only hit fused in")
	}
}

// One page that holds every query word, such as a generated hub, must not
// change how the dense list is weighted for all the others (know ERG-1882).
func TestDenseWeightIgnoresGate(t *testing.T) {
	t.Parallel()
	dense := func(withHub bool) *Dense {
		dir := testutil.CopyFixture(t, "instance-basic")
		if withHub {
			hub := filepath.Join(dir, "knowledge", "_hubs", "hub-infra.md")
			if err := os.MkdirAll(filepath.Dir(hub), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(hub, []byte("# Infra\n\n- undo previous\n"), 0o600); err != nil {
				t.Fatal(err)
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
		emb := &testutil.FakeEmbedder{}
		if _, err := ix.SyncVectors(t.Context(), emb, nil); err != nil {
			t.Fatal(err)
		}
		return query(t, New(ix).WithEmbedder(emb), "undo previous", 50).Dense
	}
	without, with := dense(false), dense(true)
	if without.Gate != GateRelaxed || with.Gate != GateStrict {
		t.Fatalf("gates: %s without the hub, %s with it", without.Gate, with.Gate)
	}
	if without.DenseWeight != 1 || with.DenseWeight != 1 {
		t.Fatalf("dense weight: %g without the hub, %g with it, want 1", without.DenseWeight, with.DenseWeight)
	}
}

func TestDenseRespectsFilters(t *testing.T) {
	t.Parallel()
	s := denseFixture(t)
	for q, ok := range map[string]func(Hit) bool{
		"undo previous kind:script": func(h Hit) bool { return h.Kind == "script" },
		"undo previous tag:database": func(h Hit) bool {
			// pytest-fixture-teardown carries the tag too, outside knowledge/**/database.
			return h.ID == "migration-rollback" || h.ID == "pytest-fixture-teardown" || strings.Contains(h.Path, "database")
		},
		"undo previous path:knowledge/infra/**": func(h Hit) bool { return strings.HasPrefix(h.Path, "knowledge/infra/") },
		"undo previous kind:inbox":              func(h Hit) bool { return h.Kind == "inbox" },
		"undo previous -tag:deploy":             func(h Hit) bool { return h.ID != "rollback-procedure" && h.ID != "deploy-flow" },
	} {
		res := query(t, s, q, 10)
		for _, h := range res.Hits {
			if !ok(h) {
				t.Errorf("%s: %s (%s, %s) breaks the filter", q, h.ID, h.Kind, h.Path)
			}
		}
	}
	if res := query(t, s, "undo previous kind:playbook", 10); res.Dense == nil || res.Dense.Candidates != 0 {
		t.Fatalf("playbooks have no vectors: %+v", res.Dense)
	}
}

func TestDenseSkipsListingsAndKeepsExact(t *testing.T) {
	t.Parallel()
	s := denseFixture(t)
	if res := query(t, s, "kind:playbook", 5); res.Dense != nil {
		t.Fatal("filter-only listing ran dense")
	}
	res := query(t, s, "deploy-flow", 5)
	if res.Dense == nil || !res.Hits[0].Exact || res.Hits[0].ID != "deploy-flow" || res.Hits[0].Score != 1 {
		t.Fatalf("exact match lost its place: %v", ids(res.Hits))
	}
	if q := s.denseQuery(Query{Groups: []Group{{Alts: []Term{{Text: "a"}, {Text: "b"}}}, {Alts: []Term{{Text: "x"}}, Neg: true}}}); q != "a b" {
		t.Fatalf("dense query text %q", q)
	}
}
