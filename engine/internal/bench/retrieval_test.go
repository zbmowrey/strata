package bench

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/testutil"

	"github.com/zbmowrey/strata/engine/internal/search"
)

func TestRetrievalMetrics(t *testing.T) {
	t.Parallel()
	g := GoldenQuery{Q: "q", Relevant: map[string]int{"a": 3, "b": 1, "z": 0}}
	q := scoreQuery(g, &search.Result{})
	if q.FirstHit != 0 || q.Recall5 != 0 || q.NDCG10 != 0 {
		t.Fatalf("empty result: %+v", q)
	}
	top := []string{"x", "b", "a"}
	if r := recallAt(g, top, 1); r != 0 {
		t.Fatalf("recall@1 %v", r)
	}
	if r := recallAt(g, top, 3); r != 1 {
		t.Fatalf("recall@3 %v", r)
	}
	if n := ndcg10(g, []string{"a", "b"}); n != 1 {
		t.Fatalf("ideal ndcg %v", n)
	}
	if n := ndcg10(g, top); n <= 0 || n >= 1 {
		t.Fatalf("ndcg %v", n)
	}
	if recallAt(GoldenQuery{}, top, 5) != 0 || ndcg10(GoldenQuery{}, top) != 0 {
		t.Fatal("no relevant docs")
	}
	m := aggregate([]QueryResult{{FirstHit: 2, Recall5: 1, NDCG10: 0.5}, {}}, []float64{1, 3}, []float64{100, 300})
	if m.MRR != 0.25 || m.Recall5 != 0.5 || m.LatP95 != 3 || m.BytesP50 != 100 {
		t.Fatalf("aggregate %+v", m)
	}
	if pct(nil, 50) != 0 {
		t.Fatal("pct empty")
	}
	rep := &RetrievalReport{Metrics: Metrics{MRR: 0.5, Recall5: 1, LatP95: 10, BytesP90: 100}}
	rep.Compare(nil)
	rep.Compare(&RetrievalBaseline{Metrics: Metrics{MRR: 0.51, Recall5: 1, LatP95: 9.5, BytesP90: 100}})
	if len(rep.Regressions) != 0 {
		t.Fatalf("within tolerance: %v", rep.Regressions)
	}
	rep.Compare(&RetrievalBaseline{Metrics: Metrics{MRR: 0.6, Recall5: 1, LatP95: 2, BytesP90: 50}})
	if len(rep.Regressions) != 3 {
		t.Fatalf("regressions: %v", rep.Regressions)
	}
}

func TestRunRetrievalAndBaseline(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadGolden(inst); fail.CodeOf(err) != fail.Usage {
		t.Fatalf("missing bench: %v", err)
	}
	testutil.WriteFile(t, dir, RetrievalFile, "- q: \"tests hang at exit\"\n  relevant: { pytest-fixture-teardown: 3 }\n")
	ix, _, err := index.Open(context.Background(), inst, index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	today := time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC)
	p, err := search.OpenPipeline(context.Background(), ix, search.PipelineOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	rep, err := RunRetrieval(context.Background(), inst, p, today, func(*search.Result) []byte { return []byte("xx") })
	if err != nil || rep.Metrics.Queries != 1 || rep.Queries[0].FirstHit == 0 || rep.Metrics.BytesP50 != 2 {
		t.Fatalf("run: %v %+v", err, rep)
	}
	if rep.Pipeline.Dense != search.DenseOff || rep.Pipeline.Reason == "" {
		t.Fatalf("pipeline without a model: %+v", rep.Pipeline)
	}
	if b, err := LoadRetrievalBaseline(inst); b != nil || err != nil {
		t.Fatal("baseline should be absent")
	}
	if err := SaveRetrievalBaseline(inst, rep, today); err != nil {
		t.Fatal(err)
	}
	b, err := LoadRetrievalBaseline(inst)
	if err != nil || b.Metrics.MRR != rep.Metrics.MRR || b.Pipeline != rep.Pipeline || b.V != 1 || b.Date != "2026-11-07" {
		t.Fatalf("baseline round trip: %v %+v", err, b)
	}
	testutil.WriteFile(t, dir, BaselineFile, "{")
	if _, err := LoadRetrievalBaseline(inst); err == nil {
		t.Fatal("corrupt baseline accepted")
	}
	testutil.WriteFile(t, dir, RetrievalFile, "not: [yaml")
	if _, err := LoadGolden(inst); fail.CodeOf(err) != fail.Usage {
		t.Fatalf("bad yaml: %v", err)
	}
}

func TestLoadGoldenGradeRange(t *testing.T) {
	t.Parallel()
	for grade, refused := range map[string]bool{"0": false, "3": false, "4": true, "1024": true, "-1": true} {
		dir := testutil.CopyFixture(t, "instance-basic")
		inst, err := config.Open(dir, "")
		if err != nil {
			t.Fatal(err)
		}
		testutil.WriteFile(t, dir, RetrievalFile, "- q: \"tests hang\"\n  relevant: { doc-a: "+grade+" }\n")
		_, err = LoadGolden(inst)
		if !refused {
			if err != nil {
				t.Errorf("grade %s: %v", grade, err)
			}
			continue
		}
		if fail.CodeOf(err) != fail.Usage || !strings.Contains(err.Error(), "tests hang") || !strings.Contains(err.Error(), "doc-a") {
			t.Errorf("grade %s: err = %v", grade, err)
		}
	}
}

// The bench must search with the shipped pipeline: the instance's synonyms
// and dense fusion when search.dense allows it. A lexical-only searcher
// misses the paraphrase below, and the report must say which pipeline ran.
func TestRunRetrievalUsesShippedPipeline(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if inst.Config.Search.Dense != config.DenseAuto {
		t.Fatalf("fixture search.dense = %q", inst.Config.Search.Dense)
	}
	testutil.WriteFile(t, dir, RetrievalFile, "- q: \"undo\"\n  relevant: { rollback-procedure: 3, migration-rollback: 2 }\n")
	ix, _, err := index.Open(context.Background(), inst, index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	today := time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC)
	size := func(*search.Result) []byte { return nil }
	run := func(o search.PipelineOptions) *RetrievalReport {
		t.Helper()
		p, err := search.OpenPipeline(context.Background(), ix, o)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		rep, err := RunRetrieval(context.Background(), inst, p, today, size)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	lexical := run(search.PipelineOptions{})
	if lexical.Pipeline.Dense != search.DenseOff || lexical.Queries[0].FirstHit != 0 {
		t.Fatalf("lexical run: %+v %+v", lexical.Pipeline, lexical.Queries[0])
	}
	fake := &testutil.FakeEmbedder{}
	hybrid := run(search.PipelineOptions{
		OpenModel:    func() (search.DenseModel, error) { return fake, nil },
		ModelPresent: func() bool { return true },
		InlineMax:    200,
	})
	if hybrid.Pipeline.Dense != search.DenseOn || hybrid.Pipeline.Model != "fake" {
		t.Fatalf("pipeline: %+v", hybrid.Pipeline)
	}
	if q := hybrid.Queries[0]; q.Recall5 == 0 || q.FirstHit == 0 || fake.Calls.Load() == 0 {
		t.Fatalf("dense did not run in the bench: %+v", q)
	}
	// A baseline from the other pipeline is shown, not compared.
	if err := SaveRetrievalBaseline(inst, hybrid, today); err != nil {
		t.Fatal(err)
	}
	base, err := LoadRetrievalBaseline(inst)
	if err != nil || base.Pipeline.Dense != search.DenseOn {
		t.Fatalf("saved pipeline: %v %+v", err, base)
	}
	lexical.Compare(base)
	if lexical.PipelineMismatch == "" || len(lexical.Regressions) != 0 || lexical.Baseline == nil || lexical.BaselinePipeline == nil {
		t.Fatalf("mismatch not reported: %+v", lexical)
	}
	hybrid.Compare(base)
	if hybrid.PipelineMismatch != "" {
		t.Fatalf("same pipeline flagged: %q", hybrid.PipelineMismatch)
	}
	// A baseline saved before pipelines were recorded was lexical-only.
	testutil.WriteFile(t, dir, BaselineFile, `{"metrics":{"mrr":0.1}}`)
	old, err := LoadRetrievalBaseline(inst)
	if err != nil || old.Pipeline.Dense != search.DenseOff {
		t.Fatalf("legacy baseline: %v %+v", err, old)
	}
}
