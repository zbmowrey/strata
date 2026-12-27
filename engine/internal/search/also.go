package search

import "slices"

// MaxAlso caps --also: each extra wording costs one more ranked search.
const MaxAlso = 4

// Interleave merges the results of several wordings of one question (strata
// search --also, R-29 in know): ids interleave round-robin across the
// rankings, the first wording first, without duplicates, and the merged list
// is cut to limit, plus the row reserved for a script (cutListing; no cut
// when limit <= 0). Each hit keeps its own score and
// explanation; Via names the wording that found it first. Dense and
// suggestions come from the first result; latencies add up.
func Interleave(rs []*Result, queries []string, limit int) *Result {
	if len(rs) == 0 {
		return &Result{}
	}
	out := &Result{Query: rs[0].Query, Dense: rs[0].Dense, Also: queries[1:], ActiveScopes: rs[0].ActiveScopes}
	seen := map[string]bool{}
	for i, more := 0, true; more; i++ {
		more = false
		for j, r := range rs {
			if i >= len(r.Hits) {
				continue
			}
			more = true
			h := r.Hits[i]
			if seen[h.ID] {
				continue
			}
			seen[h.ID] = true
			h.Via = queries[j]
			out.Hits = append(out.Hits, h)
		}
	}
	out.Total = len(out.Hits)
	for _, r := range rs {
		out.Total = max(out.Total, r.Total)
		out.Stale = max(out.Stale, r.Stale)
		out.MS += r.MS
	}
	if limit > 0 {
		out.Hits = cutListing(out.Hits, limit)
	}
	if len(out.Hits) == 0 {
		out.Suggestions = rs[0].Suggestions
	}
	out.DemotedScopes = unlisted(rs[0].DemotedScopes, out.Hits)
	return out
}

// unlisted keeps the demoted-scope reports whose scope has no hit in hits
// (another wording may have listed one).
func unlisted(ds []DemotedScope, hits []Hit) []DemotedScope {
	var out []DemotedScope
	for _, d := range ds {
		if !slices.ContainsFunc(hits, func(h Hit) bool { return slices.Contains(h.Scopes, d.Name) }) {
			out = append(out, d)
		}
	}
	return out
}
