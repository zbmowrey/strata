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

// minCoveragePct is the share of eligible documents, in percent, that must
// have a vector before the dense list is fused. Fusion lifts whatever has a
// vector over what has none, so an index with few of them ranks worse than
// lexical search alone. On know's 428 judged questions (ERG-2536) nDCG@10
// was 0.518 lexical only and 0.392, 0.411, 0.457, 0.501, 0.528, 0.543 and
// 0.566 with 6, 20, 50, 70, 77, 85 and 100% of the vectors.
const minCoveragePct = 75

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
}

// Same reports whether two pipelines rank alike (the reason is prose).
func (p PipelineInfo) Same(o PipelineInfo) bool { return p.Dense == o.Dense && p.Model == o.Model }

// String is the one-line form: `dense on (model; reason)`.
func (p PipelineInfo) String() string {
	if p.Model == "" {
		return fmt.Sprintf("dense %s (%s)", p.Dense, p.Reason)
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
	// Inline bounds the missing vectors embedded before the search; the next
	// search continues where this one stopped. Zero embeds all of them.
	Inline index.VectorLimit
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

// catchUp ends the advisories about missing vectors.
const catchUp = "Each search adds some; `strata embed index` adds all now"

func denseOff(reason string, args ...any) (DenseModel, PipelineInfo) {
	return nil, PipelineInfo{Dense: DenseOff, Reason: fmt.Sprintf(reason, args...)}
}

// denseModel returns the model to fuse with lexical search, or nil (with one
// advisory) when search.dense is auto but dense search cannot run. It adds
// missing vectors first, within Inline, unless NoRefresh, and says so when
// some are still missing afterwards.
func denseModel(ctx context.Context, inst *config.Instance, ix *index.Index, o PipelineOptions) (DenseModel, PipelineInfo) {
	if inst.Config.Search.Dense != config.DenseAuto {
		return denseOff("search.dense = %q", inst.Config.Search.Dense)
	}
	if o.OpenModel == nil || o.ModelPresent == nil || !o.ModelPresent() {
		// Not installed: lexical search, silently (the default is "auto").
		return denseOff("embedding model not installed (%s)", EmbedFix)
	}
	m, err := o.OpenModel()
	if err != nil {
		o.Warn("dense search skipped (search.dense = \"auto\"): %v (fix: %s); results are lexical only", err, EmbedFix)
		return denseOff("embedding model did not load (%s)", EmbedFix)
	}
	var st index.VectorStats
	if !o.NoRefresh {
		if st, err = ix.SyncVectorsUpTo(ctx, m, o.Inline, o.Embedding); err != nil {
			o.Warn("dense vectors not refreshed: %v", err)
		}
	}
	have, eligible, err := ix.VectorCounts(ctx, m.ModelID())
	if err != nil || have == 0 {
		_ = m.Close()
		o.Warn("dense search skipped: the index has no vectors yet (fix: strata embed index); results are lexical only")
		return denseOff("the index has no vectors (strata embed index)")
	}
	missing := eligible - have
	if 100*have < minCoveragePct*eligible {
		_ = m.Close()
		o.Warn("dense search is off until %d%% of the documents have vectors: %d of %d still need one; results are lexical only. %s", minCoveragePct, missing, eligible, catchUp)
		return denseOff("%d of %d documents need vectors (strata embed index)", missing, eligible)
	}
	if missing > 0 && (st.Left > 0 || st.Skipped) {
		o.Warn("dense search is incomplete: %d of %d documents still need vectors and are found by their words only. %s", missing, eligible, catchUp)
	}
	return m, PipelineInfo{Dense: DenseOn, Model: m.ModelID(), Reason: fmt.Sprintf("%d of %d documents have vectors", have, eligible)}
}
