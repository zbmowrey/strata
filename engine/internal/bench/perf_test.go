package bench

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/knowledge"
	"github.com/zbmowrey/strata/engine/internal/lint"
	"github.com/zbmowrey/strata/engine/internal/search"
	"github.com/zbmowrey/strata/engine/internal/textsim"
)

// corpusDir returns a generated 10k corpus, cached across runs under
// $STRATA_BENCH_CORPUS (or the OS temp dir).
func corpusDir(b *testing.B) string {
	b.Helper()
	dir := os.Getenv("STRATA_BENCH_CORPUS")
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "strata-bench-corpus-10k-seed1")
	}
	if _, err := os.Stat(filepath.Join(dir, ".strata", "config.toml")); err != nil {
		if err := GenerateCorpus(dir, DefaultCorpus); err != nil {
			b.Fatal(err)
		}
	}
	return dir
}

func openBench(b *testing.B) (*config.Instance, *index.Index) {
	b.Helper()
	inst, err := config.Open(corpusDir(b), "")
	if err != nil {
		b.Fatal(err)
	}
	ix, _, err := index.Open(context.Background(), inst, index.Options{})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = ix.Close() })
	return inst, ix
}

func BenchmarkFreshness(b *testing.B) {
	_, ix := openBench(b)
	b.ResetTimer()
	for b.Loop() {
		if _, err := ix.Refresh(context.Background(), false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSearch(b *testing.B) {
	_, ix := openBench(b)
	q, _ := search.Parse("kalo tenmo")
	s := search.New(ix)
	b.ResetTimer()
	for b.Loop() {
		if _, err := s.Search(context.Background(), search.Request{Query: q, Limit: 10}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkShow10(b *testing.B) {
	inst, ix := openBench(b)
	s := search.New(ix)
	q, _ := search.Parse("kalo")
	res, err := s.Search(context.Background(), search.Request{Query: q, Limit: 10})
	if err != nil {
		b.Fatal(err)
	}
	ids := make([]string, 0, 10)
	for _, h := range res.Hits {
		ids = append(ids, h.ID)
	}
	b.ResetTimer()
	for b.Loop() {
		if _, err := s.Show(context.Background(), inst.Root, search.ShowRequest{IDs: ids}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRefresh10(b *testing.B) {
	inst, ix := openBench(b)
	files, err := sampleFiles(inst.Root, 10)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	i := 0
	for b.Loop() {
		i++
		for _, f := range files {
			if err := appendLine(f, "\nbench "+string(rune('a'+i%26))+"\n"); err != nil {
				b.Fatal(err)
			}
		}
		if _, err := ix.Refresh(context.Background(), false); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkStopHubs is the stop hook's hub regeneration after one own-work
// shard changed (docs/spec/14 §5: ≤ 300 ms at 10k shards).
func BenchmarkStopHubs(b *testing.B) {
	inst, _ := openBench(b)
	files, err := sampleFiles(inst.Root, 1)
	if err != nil {
		b.Fatal(err)
	}
	rel, _ := filepath.Rel(inst.Root, files[0])
	st := knowledge.New(inst, nil, nil)
	b.ResetTimer()
	i := 0
	for b.Loop() {
		i++
		if err := appendLine(files[0], "\nbench "+string(rune('a'+i%26))+"\n"); err != nil {
			b.Fatal(err)
		}
		if _, err := st.RefreshHubs(context.Background(), []string{filepath.ToSlash(rel)}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkStopLint10 is strata-lint's stop stage over ten changed files,
// write-time rules included (docs/spec/14 §9: stop ≤ 2 s).
func BenchmarkStopLint10(b *testing.B) {
	inst, _ := openBench(b)
	files, err := sampleFiles(inst.Root, 10)
	if err != nil {
		b.Fatal(err)
	}
	rels := make([]string, len(files))
	for i, f := range files {
		r, _ := filepath.Rel(inst.Root, f)
		rels[i] = filepath.ToSlash(r)
	}
	b.ResetTimer()
	for b.Loop() {
		if _, err := lint.Run(inst, lint.Options{Paths: rels, Stage: lint.StageStop, Scope: lint.Scope{OwnKnown: true, Own: rels}}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkNewShardSimilar is `strata new shard`'s similarity check (and
// `strata file --new`'s) against the whole corpus (docs/spec/14 §4).
func BenchmarkNewShardSimilar(b *testing.B) {
	inst, _ := openBench(b)
	st := knowledge.New(inst, nil, nil)
	q := textsim.Doc{ID: "bench-new-shard", Title: "Connection pool size for the worker fleet", Body: "Every worker opens a connection pool whose size follows the number of threads it runs."}
	b.ResetTimer()
	for b.Loop() {
		if _, err := st.Similar(q); err != nil {
			b.Fatal(err)
		}
	}
}
