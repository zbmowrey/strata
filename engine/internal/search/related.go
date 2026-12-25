package search

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/textsim"
)

// relatedTerms caps the words a related-shards query uses; a related shard
// must share at least relatedMinShared of them with the text (fewer only
// when the text has fewer), so one common word ("down", "mode") is not
// relatedness; relatedPool × limit candidates are ranked before that floor.
const (
	relatedTerms     = 12
	relatedMinShared = 2
	relatedPool      = 5
)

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
// query over its distinctive words and kept only when they share at least
// two of those words with it (the relevance floor). `strata capture` prints
// them so the session can file the capture into one (deliberate command
// output, D-006). The query and the word count read one snapshot of the index.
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
	pool := limit
	if limit > 0 && limit <= MaxLimit {
		pool = min(MaxLimit, limit*relatedPool)
	}
	q := Query{Groups: []Group{{Alts: alts}}, Filters: []Filter{{Key: fKind, Value: "shard"}}}
	snap, done, err := s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	res, err := snap.search(ctx, Request{Query: q, Raw: strings.Join(words, " OR "), Limit: pool, Scope: Scope{Today: today}})
	if err != nil {
		return nil, err
	}
	shared, err := snap.sharedWords(ctx, res.Hits, words)
	if err != nil {
		return nil, err
	}
	need := min(relatedMinShared, len(words))
	var out []Hit
	for _, h := range res.Hits {
		if shared[h.rowid] >= need && len(out) < limit {
			out = append(out, h)
		}
	}
	return out, nil
}

// sharedWords counts, per hit, how many of words its indexed text matches
// (with the index's stemming).
func (s *Searcher) sharedWords(ctx context.Context, hits []Hit, words []string) (map[int64]int, error) {
	out := map[int64]int{}
	if len(hits) == 0 {
		return out, nil
	}
	ids := make([]int64, 0, len(hits))
	for _, h := range hits {
		ids = append(ids, h.rowid)
	}
	q := "SELECT rowid FROM docs_fts WHERE docs_fts MATCH ? AND rowid IN (" + int64List(ids) + ")"
	for _, w := range words {
		if err := s.countMatches(ctx, q, ftsTerm(Term{Text: w}), out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Searcher) countMatches(ctx context.Context, q, term string, out map[int64]int) error {
	if term == "" {
		return nil
	}
	rows, err := s.db().QueryContext(ctx, q, term)
	if err != nil {
		return fmt.Errorf("related: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return fmt.Errorf("related: %w", err)
		}
		out[id]++
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("related: %w", err)
	}
	return nil
}
