package garden

import (
	"math"

	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/textsim"
)

// duplicates finds shard pairs with near-identical names (trigram Dice, or
// an alias equal to the other's id) or bodies (MinHash Jaccard). Negated
// twins (contradictions) and pairs recorded in distinct_from are skipped.
func (r *run) duplicates() error {
	shards := r.data.shards
	for _, p := range textsim.NewDupes(dupDocs(shards)).Pairs() {
		a, b := shards[p.A], shards[p.B]
		ev := map[string]any{"paths": []string{a.Src, b.Src}}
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
		r.add(newTask(MergeDuplicates, risk, "merge into the better-sourced shard; keep the other id as an alias", []string{a.ID, b.ID}, ev))
	}
	return nil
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
