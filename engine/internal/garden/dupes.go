package garden

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/textsim"
)

// Duplicate signals recorded in a merge-duplicates task's evidence.
const (
	SignalLexical = "lexical"       // a title, alias or body rule matched
	SignalBoth    = "lexical+dense" // a lexical rule and the embedding cosine matched
	SignalDense   = "dense"         // only the embedding cosine matched: a possible duplicate
)

// lexicalRank orders lexical duplicates before every dense-only candidate
// (whose rank is its cosine, at most 1).
const lexicalRank = 2

// duplicates finds shard pairs with near-identical names (trigram Dice, or
// an alias equal to the other's id) or bodies (MinHash Jaccard), and pairs
// whose stored embeddings are closer than `[dupes] dense_threshold`. Negated
// twins (contradictions) and pairs recorded in distinct_from are skipped.
// Dense-only pairs are possible duplicates to compare, never to merge
// unseen; the plan keeps the `[dupes] max_dense_tasks` closest.
func (r *run) duplicates() error {
	shards := r.data.shards
	docs := dupDocs(shards)
	threshold := r.attachVectors(docs)
	var dense []Task
	for _, p := range textsim.NewDupes(docs).WithDense(threshold).Pairs() {
		a, b := shards[p.A], shards[p.B]
		ev := map[string]any{"paths": []string{a.Src, b.Src}, "signal": SignalLexical}
		if p.TitleDice > 0 {
			ev["title_dice"] = round2(p.TitleDice)
		}
		if p.BodyJaccard > 0 {
			ev["body_jaccard"] = round2(p.BodyJaccard)
		}
		risk := Low
		if a.Trust == trustUserStated || b.Trust == trustUserStated {
			risk = Medium
		}
		if p.Cosine > 0 {
			ev["cosine"] = round2(p.Cosine)
			ev["signal"] = SignalBoth
		}
		if p.Lexical() {
			t := newTask(MergeDuplicates, risk, "merge into the better-sourced shard; keep the other id as an alias", []string{a.ID, b.ID}, ev)
			t.Rank = lexicalRank
			r.add(t)
			continue
		}
		ev["signal"] = SignalDense
		ev["linked"] = slices.Contains(r.data.inbound[a.ID], b.ID) || slices.Contains(r.data.inbound[b.ID], a.ID)
		t := newTask(MergeDuplicates, risk, fmt.Sprintf("possible duplicate (embedding cosine %.2f): compare, then merge or declare distinct_from", p.Cosine), []string{a.ID, b.ID}, ev)
		t.Rank = math.Round(p.Cosine*1e4) / 1e4
		dense = append(dense, t)
	}
	slices.SortStableFunc(dense, func(a, b Task) int { return cmp.Compare(b.Rank, a.Rank) })
	limit := r.inst.Config.Dupes.MaxDenseTasks
	if len(dense) > limit {
		r.plan.Warnings = append(r.plan.Warnings, fmt.Sprintf("merge-duplicates: %d dense candidates at cosine >= %g; planned the %d closest ([dupes] max_dense_tasks)", len(dense), threshold, limit))
		dense = dense[:limit]
	}
	for _, t := range dense {
		r.add(t)
	}
	return nil
}

// attachVectors sets each document's stored embedding and returns the dense
// threshold, or 0 (lexical only) when the dense signal is off or no vectors
// are stored. It embeds nothing. A garden worktree starts with an empty
// index, so it reads the main instance's vectors when its own has none.
func (r *run) attachVectors(docs []textsim.Doc) float64 {
	cfg := r.inst.Config
	if cfg.Dupes.DenseThreshold <= 0 || cfg.Search.Dense != config.DenseAuto {
		return 0
	}
	vecs, err := index.StoredShardVectors(r.ctx, r.inst, embed.VectorModelID)
	if err == nil && len(vecs) == 0 {
		if main, mErr := MainInstance(r.inst); mErr == nil && main.Root != r.inst.Root {
			vecs, err = index.StoredShardVectors(r.ctx, main, embed.VectorModelID)
		}
	}
	if err != nil {
		r.plan.Warnings = append(r.plan.Warnings, "merge-duplicates: stored embeddings unreadable, lexical rules only: "+err.Error())
		return 0
	}
	if len(vecs) == 0 {
		return 0
	}
	byID := make(map[string][]float32, len(vecs))
	for _, v := range vecs {
		byID[v.ID] = v.Vec
	}
	for i := range docs {
		docs[i].Vec = byID[docs[i].ID]
	}
	return cfg.Dupes.DenseThreshold
}

// metaStrings reads a frontmatter list of strings.
func metaStrings(r *index.Record, key string) []string {
	list, _ := r.Meta[key].([]any)
	out := make([]string, 0, len(list))
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// dupDocs converts index records to the duplicate detector's documents.
func dupDocs(recs []*index.Record) []textsim.Doc {
	out := make([]textsim.Doc, len(recs))
	for i, r := range recs {
		out[i] = r.DupDoc()
	}
	return out
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }
