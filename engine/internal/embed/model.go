package embed

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
)

// Config is the subset of a BERT config.json the encoder needs.
type Config struct {
	ModelType    string  `json:"model_type"`
	HiddenAct    string  `json:"hidden_act"`
	Hidden       int     `json:"hidden_size"`
	Heads        int     `json:"num_attention_heads"`
	Layers       int     `json:"num_hidden_layers"`
	Intermediate int     `json:"intermediate_size"`
	MaxPositions int     `json:"max_position_embeddings"`
	Vocab        int     `json:"vocab_size"`
	TypeVocab    int     `json:"type_vocab_size"`
	Eps          float64 `json:"layer_norm_eps"`
}

func (c *Config) validate() error {
	switch {
	case c.ModelType != "bert":
		return fmt.Errorf("model_type %q is not bert", c.ModelType)
	case c.HiddenAct != "gelu":
		return fmt.Errorf("hidden_act %q is not gelu", c.HiddenAct)
	case c.Hidden <= 0 || c.Heads <= 0 || c.Hidden%c.Heads != 0:
		return fmt.Errorf("hidden_size %d not divisible by %d heads", c.Hidden, c.Heads)
	case c.Layers <= 0 || c.Intermediate <= 0 || c.MaxPositions < 2 || c.Vocab <= 0 || c.TypeVocab <= 0:
		return errors.New("implausible dimensions in config.json")
	}
	return nil
}

type layer struct {
	qW, qB, kW, kB, vW, vB, oW, oB, ln1W, ln1B []float32
	iW, iB, o2W, o2B, ln2W, ln2B               []float32
}

// Model is a loaded BERT encoder with its tokenizer. It is safe for
// concurrent use; Close unmaps the weights.
type Model struct {
	w                              *weights
	tok                            *Tokenizer
	id                             string
	word, pos, typ, embLnW, embLnB []float32
	layers                         []layer
	cfg                            Config
}

// Load opens the model in dir (model.safetensors, config.json, vocab.txt).
// id names it in the index (ModelID for the pinned model).
func Load(dir, id string) (*Model, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "config.json")) //nolint:gosec // G304: inside the model directory
	if err != nil {
		return nil, fmt.Errorf("model config: %w", err)
	}
	m := &Model{id: id + DocRecipe}
	if err := json.Unmarshal(raw, &m.cfg); err != nil {
		return nil, fmt.Errorf("model config: %w", err)
	}
	if m.cfg.Eps == 0 {
		m.cfg.Eps = 1e-12
	}
	if err := m.cfg.validate(); err != nil {
		return nil, fmt.Errorf("model config: %w", err)
	}
	if m.tok, err = LoadTokenizer(filepath.Join(dir, "vocab.txt"), m.cfg.MaxPositions); err != nil {
		return nil, err
	}
	if m.w, err = openWeights(filepath.Join(dir, "model.safetensors")); err != nil {
		return nil, err
	}
	if err := m.bind(); err != nil {
		_ = m.w.close()
		return nil, err
	}
	return m, nil
}

// bind resolves every tensor view, checking shapes against the config.
func (m *Model) bind() error {
	c := &m.cfg
	hid, nIn := c.Hidden, c.Intermediate
	var err error
	get := func(name string, shape ...int) []float32 {
		if err != nil {
			return nil
		}
		var t []float32
		t, err = m.w.f32(name, shape...)
		return t
	}
	m.word = get("embeddings.word_embeddings.weight", c.Vocab, hid)
	m.pos = get("embeddings.position_embeddings.weight", c.MaxPositions, hid)
	m.typ = get("embeddings.token_type_embeddings.weight", c.TypeVocab, hid)
	m.embLnW = get("embeddings.LayerNorm.weight", hid)
	m.embLnB = get("embeddings.LayerNorm.bias", hid)
	m.layers = make([]layer, c.Layers)
	for i := range m.layers {
		p := "encoder.layer." + strconv.Itoa(i) + "."
		m.layers[i] = layer{
			qW: get(p+"attention.self.query.weight", hid, hid), qB: get(p+"attention.self.query.bias", hid),
			kW: get(p+"attention.self.key.weight", hid, hid), kB: get(p+"attention.self.key.bias", hid),
			vW: get(p+"attention.self.value.weight", hid, hid), vB: get(p+"attention.self.value.bias", hid),
			oW: get(p+"attention.output.dense.weight", hid, hid), oB: get(p+"attention.output.dense.bias", hid),
			ln1W: get(p+"attention.output.LayerNorm.weight", hid), ln1B: get(p+"attention.output.LayerNorm.bias", hid),
			iW: get(p+"intermediate.dense.weight", nIn, hid), iB: get(p+"intermediate.dense.bias", nIn),
			o2W: get(p+"output.dense.weight", hid, nIn), o2B: get(p+"output.dense.bias", hid),
			ln2W: get(p+"output.LayerNorm.weight", hid), ln2B: get(p+"output.LayerNorm.bias", hid),
		}
	}
	return err
}

// Close releases the weights; the model must not be used afterwards.
func (m *Model) Close() error {
	if err := m.w.close(); err != nil {
		return fmt.Errorf("close model: %w", err)
	}
	return nil
}

// ModelID implements Embedder.
func (m *Model) ModelID() string { return m.id }

// Dim is the vector dimension.
func (m *Model) Dim() int { return m.cfg.Hidden }

// Tokenizer returns the model's tokenizer.
func (m *Model) Tokenizer() *Tokenizer { return m.tok }

// Embed implements Embedder: a document vector over at most DocMaxTokens
// tokens (the final [SEP] kept).
func (m *Model) Embed(text string) []float32 {
	return m.EmbedIDs(truncateIDs(m.tok.Encode(text), DocMaxTokens))
}

// EmbedQuery implements Embedder: bge's query instruction, then the encoder
// (truncated at the model's own limit).
func (m *Model) EmbedQuery(text string) []float32 {
	return m.EmbedIDs(m.tok.Encode(QueryPrefix + text))
}

// truncateIDs keeps the first n-1 ids and the last one ([SEP]).
func truncateIDs(ids []int32, n int) []int32 {
	if len(ids) <= n || n < 2 {
		return ids
	}
	out := append(make([]int32, 0, n), ids[:n-1]...)
	return append(out, ids[len(ids)-1])
}

// EmbedIDs runs the encoder over token ids and returns the L2-normalised
// CLS vector.
func (m *Model) EmbedIDs(ids []int32) []float32 {
	c := &m.cfg
	hid, nTok := c.Hidden, len(ids)
	h := make([]float32, nTok*hid)
	for t, id := range ids {
		r := h[t*hid : (t+1)*hid]
		we := m.word[int(id)*hid : (int(id)+1)*hid]
		pe := m.pos[t*hid : (t+1)*hid]
		for i := range r {
			r[i] = we[i] + pe[i] + m.typ[i]
		}
	}
	layerNorm(h, m.embLnW, m.embLnB, hid, c.Eps)
	s := newScratch(c, nTok)
	for i := range m.layers {
		h = m.encode(&m.layers[i], h, s)
	}
	return normalize(h[:hid])
}

// scratch holds one forward pass's activations, reused across layers.
type scratch struct {
	q, k, v, ctx, att, mid, out []float32
	heads                       []headScratch
	nTok                        int
}

func newScratch(c *Config, nTok int) *scratch {
	hid := c.Hidden
	s := &scratch{
		nTok: nTok, q: make([]float32, nTok*hid), k: make([]float32, nTok*hid), v: make([]float32, nTok*hid),
		ctx: make([]float32, nTok*hid), att: make([]float32, nTok*hid), mid: make([]float32, nTok*c.Intermediate), out: make([]float32, nTok*hid),
		heads: make([]headScratch, c.Heads),
	}
	for i := range s.heads {
		s.heads[i] = newHeadScratch(nTok, hid/c.Heads)
	}
	return s
}

// encode runs one transformer layer over h and returns the new hidden state
// (one of the scratch buffers; h becomes scratch).
func (m *Model) encode(ly *layer, h []float32, s *scratch) []float32 {
	hid, nTok := m.cfg.Hidden, s.nTok
	linear(nTok,
		linJob{y: s.q, x: h, w: ly.qW, b: ly.qB, in: hid, out: hid},
		linJob{y: s.k, x: h, w: ly.kW, b: ly.kB, in: hid, out: hid},
		linJob{y: s.v, x: h, w: ly.vW, b: ly.vB, in: hid, out: hid})
	m.attention(s)
	linear(nTok, linJob{y: s.att, x: s.ctx, w: ly.oW, b: ly.oB, in: hid, out: hid})
	for i := range s.att {
		s.att[i] += h[i]
	}
	layerNorm(s.att, ly.ln1W, ly.ln1B, hid, m.cfg.Eps)
	linear(nTok, linJob{y: s.mid, x: s.att, w: ly.iW, b: ly.iB, in: hid, out: m.cfg.Intermediate, gelu: true})
	linear(nTok, linJob{y: s.out, x: s.mid, w: ly.o2W, b: ly.o2B, in: m.cfg.Intermediate, out: hid})
	for i := range s.out {
		s.out[i] += s.att[i]
	}
	layerNorm(s.out, ly.ln2W, ly.ln2B, hid, m.cfg.Eps)
	next := s.out
	s.out = h
	return next
}

func layerNorm(x, w, b []float32, hid int, eps float64) {
	for t := 0; t < len(x)/hid; t++ {
		r := x[t*hid : (t+1)*hid]
		var mean float64
		for _, v := range r {
			mean += float64(v)
		}
		mean /= float64(hid)
		var vr float64
		for _, v := range r {
			d := float64(v) - mean
			vr += d * d
		}
		inv := 1 / math.Sqrt(vr/float64(hid)+eps)
		for i, v := range r {
			r[i] = float32((float64(v)-mean)*inv)*w[i] + b[i]
		}
	}
}

func normalize(v []float32) []float32 {
	out := make([]float32, len(v))
	var n float64
	for _, x := range v {
		n += float64(x) * float64(x)
	}
	n = math.Sqrt(n)
	if n == 0 {
		return out
	}
	for i, x := range v {
		out[i] = float32(float64(x) / n)
	}
	return out
}
