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
// "<dir> <rev>:<path>" refs need git, globs and brace lists a listing, and missing files may only mean
// another machine: all are left to the garden's reverify-drift.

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

// cited is one hashed file source of a document, resolved to a path.
type cited struct {
	path, ref, hash string
}

// driftedRefs returns, per key, the refs of hashed sources whose
// working-tree file now has a different content hash, in the order the
// document lists them (never map order: the output must be stable).
func (s *Searcher) driftedRefs(ctx context.Context, sources map[int64][]hashedSource) map[int64][]string {
	byKey, paths := s.citedFiles(sources)
	now := s.ix.FileHashes(ctx, paths)
	out := map[int64][]string{}
	for key, cs := range byKey {
		for _, c := range cs {
			if h, ok := now[c.path]; ok && !h.Matches(c.hash) {
				out[key] = append(out[key], c.ref)
			}
		}
	}
	return out
}

// citedFiles keeps the checkable sources of each key, in their order, and
// lists the distinct paths they cite.
func (s *Searcher) citedFiles(sources map[int64][]hashedSource) (byKey map[int64][]cited, paths []string) {
	home, _ := os.UserHomeDir()
	root := s.ix.Instance().Root
	byKey = map[int64][]cited{}
	seen := map[string]bool{}
	for key, srcs := range sources {
		for _, src := range srcs {
			if src.Kind != srcref.KindFile || !srcref.ValidHash(src.Hash) {
				continue
			}
			r, ok := srcref.Parse(src.Ref, root, home)
			if !ok || r.Rev != "" || r.Versioned() {
				continue
			}
			if !seen[r.Path] {
				seen[r.Path] = true
				paths = append(paths, r.Path)
			}
			byKey[key] = append(byKey[key], cited{path: r.Path, ref: src.Ref, hash: src.Hash})
		}
	}
	return byKey, paths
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
