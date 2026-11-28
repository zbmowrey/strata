package search

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/textsim"
)

// relatedTerms caps the words a related-shards query uses.
const relatedTerms = 12

// stopWords are left out of a related-shards query: they match everything.
var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the and for with that this from are was were has have had not but you your its into
	when then than they them there what which who will would can could should also all any our out use used uses using via
	per after before about because does did don isn aren its it's one two get got how why where only just more most some
	such very each other over under been being both same like make makes made need needs must may might`) {
		stopWords[w] = true
	}
}

// Related returns up to limit unarchived shards related to text, ranked by an OR
// query over its distinctive words. `strata capture` prints them so the
// session can file the capture into one (deliberate command output, D-006).
func (s *Searcher) Related(ctx context.Context, text string, limit int, today time.Time) ([]Hit, error) {
	var alts []Term
	var words []string
	for _, w := range textsim.Words(text) {
		if len(w) < 3 || stopWords[w] || slices.Contains(words, w) {
			continue
		}
		words = append(words, w)
		alts = append(alts, Term{Text: w})
		if len(words) == relatedTerms {
			break
		}
	}
	if len(alts) == 0 {
		return nil, nil
	}
	q := Query{Groups: []Group{{Alts: alts}}, Filters: []Filter{{Key: fKind, Value: "shard"}}}
	res, err := s.Search(ctx, Request{Query: q, Raw: strings.Join(words, " OR "), Limit: limit, Scope: Scope{Today: today}})
	if err != nil {
		return nil, err
	}
	return res.Hits, nil
}
