package search

import (
	"slices"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func quartzMiss(tb testing.TB, raw string) (*Searcher, Request) {
	tb.Helper()
	dir := tb.TempDir()
	testutil.WriteFile(tb, dir, ".strata/config.toml", "[search]\ndense='off'\n")
	testutil.WriteFile(tb, dir, "knowledge/ops/quartz.md", `---
id: quartz
title: Quartz protocol
summary: Handling quartz samples
type: decision
status: active
trust: verified
created: 2026-11-01
updated: 2026-11-01
tags: []
---
Quartz sample handling.
`)
	inst, err := config.Open(dir, "")
	if err != nil {
		tb.Fatal(err)
	}
	ix, _, err := index.Open(tb.Context(), inst, index.Options{})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = ix.Close() })
	q, err := Parse(raw)
	if err != nil {
		tb.Fatal(err)
	}
	return New(ix), Request{Query: q, Raw: raw, Limit: 2, Scope: Scope{Today: today}}
}

func TestPreviewMiss(t *testing.T) {
	t.Parallel()
	s, req := quartzMiss(t, "quartz tag:foo")
	res, err := s.Search(t.Context(), req)
	if err != nil || !slices.Contains(res.Suggestions, "try removing filter tag:foo (1 results)") {
		t.Fatalf("ordinary miss: %v %v", res, err)
	}
	req.ModulePreview = true
	res, err = s.Search(t.Context(), req)
	if err != nil || len(res.Hits) != 0 || len(res.Suggestions) != 0 {
		t.Fatalf("preview: %v %v", res, err)
	}
}

func BenchmarkPreviewMiss(b *testing.B) {
	s, req := quartzMiss(b, "quartz tag:foo kind:shard type:decision")
	for _, mode := range []string{"ordinary", "preview"} {
		b.Run(mode, func(b *testing.B) {
			r := req
			r.ModulePreview = mode == "preview"
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				res, err := s.Search(ctx, r)
				if err != nil || len(res.Hits) != 0 {
					b.Fatalf("unexpected result: %v %v", res, err)
				}
			}
		})
	}
}
