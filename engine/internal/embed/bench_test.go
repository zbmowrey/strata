package embed

import (
	"strings"
	"testing"
)

func benchModel(b *testing.B) *Model {
	b.Helper()
	dir, err := DefaultDir()
	if err != nil || !Stat(dir, Files).Installed {
		b.Skip("model not installed")
	}
	m, err := Load(dir, ModelID)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = m.Close() })
	return m
}

// BenchmarkEmbedQuery is a 12-word query (with the bge query prefix).
func BenchmarkEmbedQuery(b *testing.B) {
	m := benchModel(b)
	for b.Loop() {
		m.EmbedQuery("how do I rotate kubernetes secrets without any downtime in production clusters")
	}
}

// BenchmarkEmbedDoc512 is a document truncated at 512 tokens.
func BenchmarkEmbedDoc512(b *testing.B) {
	m := benchModel(b)
	doc := strings.Repeat("The index refresh walks the corpus, hashes changed files and rewrites their rows. ", 60)
	for b.Loop() {
		m.Embed(doc)
	}
}
