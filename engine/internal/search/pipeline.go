package search

import (
	"context"
	"fmt"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/index"
)

// EmbedFix is the remedy for a missing or damaged embedding model.
const EmbedFix = "strata embed install"

// Dense states of a pipeline.
const (
	DenseOn  = "on"
	DenseOff = "off"
)

// DenseModel is an embedder holding resources (the mapped weights).
type DenseModel interface {
	embed.Embedder
	Close() error
}

// PipelineInfo says what a pipeline runs. The retrieval bench prints it and
// saves it with the baseline, so a lexical-only run is never compared with
// a hybrid one unnoticed.
type PipelineInfo struct {
	Dense  string `json:"dense"` // DenseOn | DenseOff
	Reason string `json:"reason"`
	Model  string `json:"model,omitempty"` // the embedding model when dense is on
	// Fusion is the fusion rule when it is not the default, G5, which older
	// baselines ran without recording it.
	Fusion string `json:"fusion,omitempty"`
}

// Same reports whether two pipelines rank alike (the reason is prose).
func (p PipelineInfo) Same(o PipelineInfo) bool {
	return p.Dense == o.Dense && p.Model == o.Model && p.Fusion == o.Fusion
}

// String is the one-line form: `dense on (model; reason)`.
func (p PipelineInfo) String() string {
	if p.Model == "" {
		return fmt.Sprintf("dense %s (%s)", p.Dense, p.Reason)
	}
	if p.Fusion != "" {
		return fmt.Sprintf("dense %s (%s; fusion %s; %s)", p.Dense, p.Model, p.Fusion, p.Reason)
	}
	return fmt.Sprintf("dense %s (%s; %s)", p.Dense, p.Model, p.Reason)
}

// PipelineOptions are the caller's side of OpenPipeline: how to load the
// model and where advisories go.
type PipelineOptions struct {
	// OpenModel loads the installed embedding model.
	OpenModel func() (DenseModel, error)
	// ModelPresent reports whether any model file exists.
	ModelPresent func() bool
	// Warn receives advisories (dense skipped and why); nil drops them.
	Warn func(format string, args ...any)
	// Embedding is told how many documents are about to be embedded; nil is fine.
	Embedding func(n int)
	// InlineMax is the most missing vectors embedded inline; more turns dense
	// off (a first index of a large knowledge base is `strata embed index`).
	InlineMax int
	// NoRefresh leaves missing vectors alone.
	NoRefresh bool
}

// Pipeline is the shipped search pipeline over one index: the instance's
// search options, its synonyms file and, when search.dense allows and the
// vectors exist, dense fusion. `strata search` and `strata bench retrieval`
// both get theirs from OpenPipeline, so the bench measures what ships.
type Pipeline struct {
	s     *Searcher
	model DenseModel
	syn   Synonyms
	Info  PipelineInfo
}

// OpenPipeline builds the pipeline for ix. Close it when done.
func OpenPipeline(ctx context.Context, ix *index.Index, o PipelineOptions) (*Pipeline, error) {
	inst := ix.Instance()
	syn, err := LoadSynonyms(inst.Path(inst.Config.Search.Synonyms))
	if err != nil {
		return nil, fmt.Errorf("synonyms: %w", err)
	}
	p := &Pipeline{s: New(ix), syn: syn}
	if o.Warn == nil {
		o.Warn = func(string, ...any) {}
	}
	p.model, p.Info = denseModel(ctx, inst, ix, o)
	if p.model != nil {
		p.s.WithEmbedder(p.model)
	}
	return p, nil
}

// Search runs req through the pipeline with the instance's synonyms.
func (p *Pipeline) Search(ctx context.Context, req Request) (*Result, error) {
	req.Synonyms = p.syn
	return p.s.Search(ctx, req)
}

// Close releases the embedding model.
func (p *Pipeline) Close() {
	if p.model != nil {
		_ = p.model.Close()
	}
}

func denseOff(reason string, args ...any) (DenseModel, PipelineInfo) {
	return nil, PipelineInfo{Dense: DenseOff, Reason: fmt.Sprintf(reason, args...)}
}

// denseModel returns the model to fuse with lexical search, or nil (with one
// advisory) when search.dense is auto but dense search cannot run. It fills
// missing vectors first unless NoRefresh.
func denseModel(ctx context.Context, inst *config.Instance, ix *index.Index, o PipelineOptions) (DenseModel, PipelineInfo) {
	if inst.Config.Search.Dense != config.DenseAuto {
		return denseOff("search.dense = %q", inst.Config.Search.Dense)
	}
	if o.OpenModel == nil || o.ModelPresent == nil || !o.ModelPresent() {
		// Not installed: lexical search, silently (the default is "auto").
		return denseOff("embedding model not installed (%s)", EmbedFix)
	}
	if !o.NoRefresh {
		if have, eligible, err := ix.VectorCounts(ctx, embed.VectorModelID); err == nil && eligible-have > o.InlineMax {
			o.Warn("dense search skipped: %d documents need vectors; run `strata embed index` once (about 40 ms each); results are lexical only", eligible-have)
			return denseOff("%d documents need vectors (strata embed index)", eligible-have)
		}
	}
	m, err := o.OpenModel()
	if err != nil {
		o.Warn("dense search skipped (search.dense = \"auto\"): %v (fix: %s); results are lexical only", err, EmbedFix)
		return denseOff("embedding model did not load (%s)", EmbedFix)
	}
	if !o.NoRefresh {
		if _, err := ix.SyncVectors(ctx, m, o.Embedding); err != nil {
			o.Warn("dense vectors not refreshed: %v", err)
		}
	}
	have, eligible, err := ix.VectorCounts(ctx, m.ModelID())
	if err != nil || have == 0 {
		_ = m.Close()
		o.Warn("dense search skipped: the index has no vectors yet (fix: strata embed index); results are lexical only")
		return denseOff("the index has no vectors (strata embed index)")
	}
	info := PipelineInfo{Dense: DenseOn, Model: m.ModelID(), Reason: fmt.Sprintf("%d of %d documents have vectors", have, eligible)}
	if f := inst.Config.Search.Fusion; f != config.FusionG5 {
		info.Fusion = f
	}
	return m, info
}
