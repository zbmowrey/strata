package cli

import (
	"cmp"
	"context"
	"slices"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/knowledge"
)

// dupeDense is the write-time dense signal: the live shards' stored vectors
// and the model, loaded on first use.
type dupeDense struct {
	model     denseModel
	shards    []index.ShardVector
	threshold float64
	advisory  float64
	failed    bool
}

// dupeDense returns the dense signal for write-time duplicate checks, or nil
// (lexical only, silently) when `[dupes] dense_threshold` and
// `dense_advisory` are both 0, search.dense is off, the model is not installed or the index holds no shard vectors.
// It embeds no stored document; call close when done.
func (a *app) dupeDense(ctx context.Context, inst *config.Instance) *dupeDense {
	cfg := inst.Config
	if (cfg.Dupes.DenseThreshold <= 0 && cfg.Dupes.DenseAdvisory <= 0) || cfg.Search.Dense != config.DenseAuto || !modelPresent() {
		return nil
	}
	shards, err := index.StoredShardVectors(ctx, inst, embed.VectorModelID)
	if err != nil || len(shards) == 0 {
		return nil
	}
	return &dupeDense{shards: shards, threshold: cfg.Dupes.DenseThreshold, advisory: cfg.Dupes.DenseAdvisory}
}

// embed returns the document embedding of text, or nil when the model does
// not load (the check then stays lexical).
func (d *dupeDense) embed(text string) []float32 {
	if d.model == nil && !d.failed {
		m, err := openDenseModel()
		if err != nil {
			d.failed = true
			return nil
		}
		d.model = m
	}
	if d.model == nil {
		return nil
	}
	return d.model.Embed(text)
}

func (d *dupeDense) close() {
	if d != nil && d.model != nil {
		_ = d.model.Close()
		d.model = nil
	}
}

// store returns the signal as the knowledge store takes it (nil stays nil).
func (d *dupeDense) store() *knowledge.Dense {
	if d == nil {
		return nil
	}
	vecs := make(map[string][]float32, len(d.shards))
	for _, s := range d.shards {
		vecs[s.ID] = s.Vec
	}
	return &knowledge.Dense{Embed: d.embed, Vectors: vecs, Threshold: d.threshold, Advisory: d.advisory}
}

// neighbour is a shard near a text in embedding space.
type neighbour struct {
	index.ShardVector
	cosine float64
}

// nearest returns every shard with its cosine to text, closest first (nil
// when the model does not load).
func (d *dupeDense) nearest(text string) []neighbour {
	qv := d.embed(text)
	if len(qv) == 0 {
		return nil
	}
	out := make([]neighbour, 0, len(d.shards))
	for _, s := range d.shards {
		if len(s.Vec) == len(qv) {
			out = append(out, neighbour{ShardVector: s, cosine: float64(embed.Cosine(qv, s.Vec))})
		}
	}
	slices.SortStableFunc(out, func(a, b neighbour) int { return cmp.Compare(b.cosine, a.cosine) })
	return out
}
