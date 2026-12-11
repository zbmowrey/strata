package search

import (
	"context"
	"encoding/json"
	"os"

	"github.com/zbmowrey/strata/engine/internal/srcref"
)

// Drift marking (docs/spec/03-search.md §6.1): a listed shard whose
// `kind: file` source carries a `hash` that no longer matches the cited
// file is marked drifted. Only the hits being returned are checked, each
// file costs one stat while its size and mtime match the index's
// source-stat cache, and nothing here changes a score or the order.
// "<dir> <rev>:<path>" refs need git and missing files may only mean
// another machine: both are left to the garden's reverify-drift.

// hashedSource is a file source with a recorded content hash.
type hashedSource struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
	Hash string `json:"hash"`
}

// markDrift sets Drifted and DriftedSources on hits. Best effort: a hit
// that cannot be checked is left unmarked.
func (s *Searcher) markDrift(ctx context.Context, hits []Hit) {
	if !s.cfg.DriftCheck || len(hits) == 0 {
		return
	}
	args := make([]any, 0, len(hits))
	for _, h := range hits {
		args = append(args, h.rowid)
	}
	rows, err := s.db().QueryContext(ctx, `SELECT rowid, json_extract(meta_json, '$.sources') FROM docs
		WHERE kind = 'shard' AND instr(meta_json, '"hash"') > 0 AND rowid IN (`+placeholders(len(args))+")", args...)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()
	sources := map[int64][]hashedSource{}
	for rows.Next() {
		var rowid int64
		var raw string
		var srcs []hashedSource
		if rows.Scan(&rowid, &raw) == nil && json.Unmarshal([]byte(raw), &srcs) == nil {
			sources[rowid] = srcs
		}
	}
	if rows.Err() != nil || len(sources) == 0 {
		return
	}
	drifted := s.driftedRefs(ctx, sources)
	for i := range hits {
		if refs := drifted[hits[i].rowid]; len(refs) > 0 {
			hits[i].Drifted, hits[i].DriftedSources = true, refs
		}
	}
}

// driftedRefs returns, per key, the refs of hashed sources whose
// working-tree file now has a different content hash.
func (s *Searcher) driftedRefs(ctx context.Context, sources map[int64][]hashedSource) map[int64][]string {
	home, _ := os.UserHomeDir()
	root := s.ix.Instance().Root
	type cited struct {
		key       int64
		ref, hash string
	}
	byPath := map[string][]cited{}
	var paths []string
	for key, srcs := range sources {
		for _, src := range srcs {
			if src.Kind != srcref.KindFile || !srcref.ValidHash(src.Hash) {
				continue
			}
			r, ok := srcref.Parse(src.Ref, root, home)
			if !ok || r.Rev != "" || r.Versioned() {
				continue
			}
			if _, seen := byPath[r.Path]; !seen {
				paths = append(paths, r.Path)
			}
			byPath[r.Path] = append(byPath[r.Path], cited{key: key, ref: src.Ref, hash: src.Hash})
		}
	}
	out := map[int64][]string{}
	for p, now := range s.ix.FileHashes(ctx, paths) {
		for _, c := range byPath[p] {
			if c.hash != now {
				out[c.key] = append(out[c.key], c.ref)
			}
		}
	}
	return out
}

// driftedMeta is driftedRefs for one document's parsed frontmatter.
func (s *Searcher) driftedMeta(ctx context.Context, meta map[string]any) []string {
	if !s.cfg.DriftCheck {
		return nil
	}
	raw, err := json.Marshal(meta["sources"])
	if err != nil {
		return nil
	}
	var srcs []hashedSource
	if json.Unmarshal(raw, &srcs) != nil {
		return nil
	}
	return s.driftedRefs(ctx, map[int64][]hashedSource{0: srcs})[0]
}
