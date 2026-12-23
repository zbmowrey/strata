package search

import (
	"errors"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func mustParse(t *testing.T, raw string) Query {
	t.Helper()
	q, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestOpenPipelineDenseDecisions(t *testing.T) {
	t.Parallel()
	_, ix := openFixture(t)
	inst := ix.Instance()
	fake := &testutil.FakeEmbedder{}
	var warned []string
	opts := func() PipelineOptions {
		return PipelineOptions{
			OpenModel:    func() (DenseModel, error) { return fake, nil },
			ModelPresent: func() bool { return true },
			Warn:         func(f string, _ ...any) { warned = append(warned, f) },
			InlineMax:    200,
		}
	}
	open := func(o PipelineOptions) *Pipeline {
		t.Helper()
		p, err := OpenPipeline(t.Context(), ix, o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	expectOff := func(name string, o PipelineOptions, reason string, warnings int) {
		t.Helper()
		warned = nil
		p := open(o)
		if p.Info.Dense != DenseOff || !strings.Contains(p.Info.Reason, reason) || p.Info.Model != "" || len(warned) != warnings {
			t.Fatalf("%s: %+v warned %q", name, p.Info, warned)
		}
		if res, err := p.Search(t.Context(), Request{Query: mustParse(t, "rollback"), Limit: 3}); err != nil || res.Dense != nil {
			t.Fatalf("%s: dense ran: %v %+v", name, err, res)
		}
	}
	expectOff("no model", PipelineOptions{}, "not installed", 0)
	o := opts()
	o.InlineMax = 1
	expectOff("large first index", o, "documents need vectors", 1)
	o = opts()
	o.OpenModel = func() (DenseModel, error) { return nil, errors.New("damaged") }
	expectOff("load failure", o, "did not load", 1)
	o = opts()
	o.NoRefresh = true
	expectOff("no vectors", o, "no vectors", 1)

	started := 0
	o = opts()
	o.Embedding = func(n int) { started = n }
	p := open(o)
	if p.Info.Dense != DenseOn || p.Info.Model != "fake" || started == 0 || !strings.Contains(p.Info.String(), "dense on (fake; ") {
		t.Fatalf("dense on: %+v started %d", p.Info, started)
	}
	res, err := p.Search(t.Context(), Request{Query: mustParse(t, "undo previous"), Limit: 5})
	if err != nil || res.Dense == nil {
		t.Fatalf("fused search: %v %+v", err, res)
	}
	if !p.Info.Same(PipelineInfo{Dense: DenseOn, Model: "fake"}) || p.Info.Same(PipelineInfo{Dense: DenseOff}) {
		t.Fatal("Same")
	}
	inst.Config.Search.Fusion = config.FusionBlend
	if b := open(opts()).Info; b.Fusion != "blend" || b.Same(p.Info) || !strings.Contains(b.String(), "fusion blend") {
		t.Fatalf("blend pipeline: %+v", b)
	}
	inst.Config.Search.Fusion = config.FusionG5

	inst.Config.Search.Dense = config.DenseOff
	expectOff("configured off", opts(), `search.dense = "off"`, 0)
	if s := (PipelineInfo{Dense: DenseOff, Reason: "r"}).String(); s != "dense off (r)" {
		t.Fatal(s)
	}
}

// The pipeline searches with the instance's synonyms file.
func TestOpenPipelineSynonyms(t *testing.T) {
	t.Parallel()
	dir, ix := openFixture(t)
	testutil.WriteFile(t, dir, ix.Instance().Config.Search.Synonyms, "zzrevert, rollback\n")
	p, err := OpenPipeline(t.Context(), ix, PipelineOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	res, err := p.Search(t.Context(), Request{Query: mustParse(t, "zzrevert"), Limit: 5})
	if err != nil || len(res.Hits) == 0 {
		t.Fatalf("synonym not applied: %v %+v", err, res)
	}
}
