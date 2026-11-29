package testutil

import (
	"hash/fnv"
	"math"
	"strings"
	"sync/atomic"
	"unicode"
)

// FakeEmbedder is a deterministic stand-in for the dense model: words in
// the same concept group share a dimension, so paraphrases with no word in
// common still land close together, as with a real embedding model.
type FakeEmbedder struct {
	Model string // ModelID (default "fake")
	Calls atomic.Int64
}

// fakeConcepts groups words that mean the same thing (one dimension each).
var fakeConcepts = [][]string{
	{"rollback", "rollbacks", "revert", "undo", "downgrade", "back", "previous"},
	{"deploy", "deploys", "deployment", "ship", "release", "rollout", "production"},
	{"cache", "caching", "cached", "stash", "lockfile", "lock", "stale"},
	{"test", "tests", "pytest", "suite", "flaky", "hang", "hangs", "fixture", "teardown"},
	{"postgres", "database", "pg", "db", "sql", "vacuum", "index"},
	{"token", "jwt", "auth", "login", "credential", "credentials", "clock"},
	{"kubernetes", "k8s", "pod", "pods", "helm", "cluster", "probe"},
	{"pagination", "cursor", "page", "pages", "paging"},
}

// fakeDim is the vector size: one dimension per concept, the rest hashed.
const (
	fakeDim   = 24
	nConcepts = 8
)

var fakeIndex = func() map[string]int {
	m := map[string]int{}
	for i, g := range fakeConcepts {
		for _, w := range g {
			m[w] = i
		}
	}
	return m
}()

// ModelID implements embed.Embedder.
func (f *FakeEmbedder) ModelID() string {
	if f.Model == "" {
		return "fake"
	}
	return f.Model
}

// Embed implements embed.Embedder.
func (f *FakeEmbedder) Embed(text string) []float32 {
	f.Calls.Add(1)
	v := make([]float32, fakeDim)
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if i, ok := fakeIndex[w]; ok {
			v[i] += 3
			continue
		}
		h := fnv.New32a()
		_, _ = h.Write([]byte(w))
		v[nConcepts+int(h.Sum32()%(fakeDim-nConcepts))] += 0.2
	}
	var n float64
	for _, x := range v {
		n += float64(x) * float64(x)
	}
	if n > 0 {
		for i := range v {
			v[i] = float32(float64(v[i]) / math.Sqrt(n))
		}
	}
	return v
}

// EmbedQuery implements embed.Embedder.
func (f *FakeEmbedder) EmbedQuery(text string) []float32 { return f.Embed(text) }

// Close implements io.Closer.
func (f *FakeEmbedder) Close() error { return nil }
