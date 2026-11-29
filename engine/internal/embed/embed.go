// Package embed is Strata's local dense-retrieval embedder: a pure-Go
// (CGO-free) BERT encoder for BAAI/bge-small-en-v1.5 with a WordPiece
// tokenizer, memory-mapped safetensors weights, CLS pooling and L2
// normalisation, plus the pinned model download (docs/embeddings.md).
//
// The math was ported from the know R-11 feasibility embedder (cosine
// 1.000000 against an fp64 reference); a NEON kernel (Go assembly, no cgo)
// serves arm64 and a pure-Go kernel serves every other platform.
package embed

// Model identity. The files are pinned to one Hugging Face revision and
// verified by sha256 (Files).
const (
	ModelID  = "bge-small-en-v1.5"
	Repo     = "BAAI/bge-small-en-v1.5"
	Revision = "5c38ec7c405ec4b44b94cc5a9bb96e735b38267a"
	Dim      = 384
	// QueryPrefix is bge's retrieval instruction for queries (not documents);
	// the R-11 measurements embedded queries with it.
	QueryPrefix = "Represent this sentence for searching relevant passages: "
	// DocMaxTokens bounds document embeddings. know R-11 measured 256 tokens
	// at -1/146 no-overlap queries against 512, for under half the indexing time.
	DocMaxTokens = 256
	// DocRecipe is appended to the model id stored with vectors, so vectors
	// built with a different document recipe are re-embedded, never mixed.
	DocRecipe = "/doc256"
	// VectorModelID is the model id stored with vectors in the index: the
	// pinned model plus the document recipe (what Load(dir, ModelID) reports).
	VectorModelID = ModelID + DocRecipe
)

// Embedder turns text into unit-length vectors.
type Embedder interface {
	// ModelID names the model; vectors from different models never mix.
	ModelID() string
	// Embed returns a document vector (L2-normalised).
	Embed(text string) []float32
	// EmbedQuery returns a query vector (L2-normalised).
	EmbedQuery(text string) []float32
}

// Cosine is the dot product of two unit vectors (their cosine similarity).
func Cosine(a, b []float32) float32 { return dot4(b, a) }
