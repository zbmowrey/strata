package embed

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"math/rand/v2" // nosemgrep: go.lang.security.audit.crypto.math_random.math-random-used -- seeded PRNG for reproducible test weights, never security
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"testing"
)

// tinyConfig is a miniature BERT so the forward pass is tested without the
// real model (dims chosen to exercise the NEON path and the Go edges).
var tinyConfig = Config{ModelType: "bert", HiddenAct: "gelu", Hidden: 12, Heads: 3, Layers: 2, Intermediate: 20, MaxPositions: 16, Vocab: 24, TypeVocab: 2, Eps: 1e-12}

// writeTinyModel writes config.json, vocab.txt and random weights to dir and
// returns the tensors by name.
func writeTinyModel(t *testing.T, dir string, c Config) map[string][]float64 {
	t.Helper()
	rng := rand.New(rand.NewPCG(1, 2))
	shapes := map[string][]int{
		"embeddings.word_embeddings.weight":       {c.Vocab, c.Hidden},
		"embeddings.position_embeddings.weight":   {c.MaxPositions, c.Hidden},
		"embeddings.token_type_embeddings.weight": {c.TypeVocab, c.Hidden},
		"embeddings.LayerNorm.weight":             {c.Hidden},
		"embeddings.LayerNorm.bias":               {c.Hidden},
	}
	for i := range c.Layers {
		p := "encoder.layer." + strconv.Itoa(i) + "."
		for _, n := range []string{"attention.self.query", "attention.self.key", "attention.self.value", "attention.output.dense"} {
			shapes[p+n+".weight"], shapes[p+n+".bias"] = []int{c.Hidden, c.Hidden}, []int{c.Hidden}
		}
		shapes[p+"intermediate.dense.weight"], shapes[p+"intermediate.dense.bias"] = []int{c.Intermediate, c.Hidden}, []int{c.Intermediate}
		shapes[p+"output.dense.weight"], shapes[p+"output.dense.bias"] = []int{c.Hidden, c.Intermediate}, []int{c.Hidden}
		for _, n := range []string{"attention.output.LayerNorm", "output.LayerNorm"} {
			shapes[p+n+".weight"], shapes[p+n+".bias"] = []int{c.Hidden}, []int{c.Hidden}
		}
	}
	names := make([]string, 0, len(shapes))
	for n := range shapes {
		names = append(names, n)
	}
	sort.Strings(names)
	header := map[string]any{"__metadata__": map[string]string{"format": "pt"}}
	tensors := map[string][]float64{}
	var data []byte
	for _, n := range names {
		size := 1
		for _, d := range shapes[n] {
			size *= d
		}
		vals := make([]float64, size)
		for i := range vals {
			vals[i] = rng.NormFloat64() * 0.5
			data = binary.LittleEndian.AppendUint32(data, math.Float32bits(float32(vals[i])))
			vals[i] = float64(float32(vals[i]))
		}
		header[n] = map[string]any{"dtype": "F32", "shape": shapes[n], "data_offsets": []int{len(data) - 4*size, len(data)}}
		tensors[n] = vals
	}
	hb, _ := json.Marshal(header)
	for (8+len(hb))%8 != 0 {
		hb = append(hb, ' ')
	}
	file := binary.LittleEndian.AppendUint64(nil, uint64(len(hb)))
	file = append(append(file, hb...), data...)
	cb, _ := json.Marshal(c)
	vocab, _ := os.ReadFile("testdata/vocab-small.txt")
	for name, b := range map[string][]byte{"model.safetensors": file, "config.json": cb, "vocab.txt": vocab} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return tensors
}

// refEmbed is a plain fp64 BERT forward pass (the R-11 numpy reference, in Go).
func refEmbed(c Config, w map[string][]float64, ids []int32) []float64 {
	H, T, d := c.Hidden, len(ids), c.Hidden/c.Heads
	h := make([][]float64, T)
	for t, id := range ids {
		h[t] = make([]float64, H)
		for i := range H {
			h[t][i] = w["embeddings.word_embeddings.weight"][int(id)*H+i] + w["embeddings.position_embeddings.weight"][t*H+i] + w["embeddings.token_type_embeddings.weight"][i]
		}
	}
	ln := func(x [][]float64, p string) {
		for _, r := range x {
			var m, v float64
			for _, e := range r {
				m += e
			}
			m /= float64(len(r))
			for _, e := range r {
				v += (e - m) * (e - m)
			}
			v /= float64(len(r))
			for i := range r {
				r[i] = (r[i]-m)/math.Sqrt(v+c.Eps)*w[p+".weight"][i] + w[p+".bias"][i]
			}
		}
	}
	lin := func(x [][]float64, p string, out int) [][]float64 {
		y := make([][]float64, len(x))
		for t, r := range x {
			y[t] = make([]float64, out)
			for o := range out {
				s := w[p+".bias"][o]
				for i, e := range r {
					s += e * w[p+".weight"][o*len(r)+i]
				}
				y[t][o] = s
			}
		}
		return y
	}
	ln(h, "embeddings.LayerNorm")
	for l := range c.Layers {
		p := "encoder.layer." + strconv.Itoa(l) + "."
		q, k, v := lin(h, p+"attention.self.query", H), lin(h, p+"attention.self.key", H), lin(h, p+"attention.self.value", H)
		ctx := make([][]float64, T)
		for i := range T {
			ctx[i] = make([]float64, H)
		}
		for hd := range c.Heads {
			for i := range T {
				sc := make([]float64, T)
				mx := math.Inf(-1)
				for j := range T {
					for e := range d {
						sc[j] += q[i][hd*d+e] * k[j][hd*d+e]
					}
					sc[j] /= math.Sqrt(float64(d))
					mx = math.Max(mx, sc[j])
				}
				var sum float64
				for j := range sc {
					sc[j] = math.Exp(sc[j] - mx)
					sum += sc[j]
				}
				for j := range T {
					for e := range d {
						ctx[i][hd*d+e] += sc[j] / sum * v[j][hd*d+e]
					}
				}
			}
		}
		a := lin(ctx, p+"attention.output.dense", H)
		for t := range T {
			for i := range H {
				a[t][i] += h[t][i]
			}
		}
		ln(a, p+"attention.output.LayerNorm")
		mid := lin(a, p+"intermediate.dense", c.Intermediate)
		for _, r := range mid {
			for i, e := range r {
				r[i] = 0.5 * e * (1 + math.Erf(e/math.Sqrt2))
			}
		}
		h = lin(mid, p+"output.dense", H)
		for t := range T {
			for i := range H {
				h[t][i] += a[t][i]
			}
		}
		ln(h, p+"output.LayerNorm")
	}
	var n float64
	for _, e := range h[0] {
		n += e * e
	}
	out := make([]float64, H)
	for i, e := range h[0] {
		out[i] = e / math.Sqrt(n)
	}
	return out
}

func TestTinyModelMatchesReference(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	w := writeTinyModel(t, dir, tinyConfig)
	m, err := Load(dir, "tiny")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	if m.ModelID() != "tiny"+DocRecipe || m.Dim() != tinyConfig.Hidden {
		t.Fatalf("id %q dim %d", m.ModelID(), m.Dim())
	}
	texts := []string{"the cat sat.", "unaffable running cat sat the cat, the cat!", "", "中文 hello cafe zurich naive the cat sat run"}
	var wg sync.WaitGroup
	for _, text := range texts { // concurrently: the model and pool are shared
		wg.Go(func() {
			ids := m.Tokenizer().Encode(text)
			got, want := m.EmbedIDs(ids), refEmbed(tinyConfig, w, ids)
			var dot float64
			for i := range got {
				dot += float64(got[i]) * want[i]
			}
			if dot < 0.99999 {
				t.Errorf("%q (%d tokens): cosine %.7f", text, len(ids), dot)
			}
		})
	}
	wg.Wait()
	q := m.EmbedQuery("cat")
	if n := Cosine(q, q); math.Abs(float64(n)-1) > 1e-5 {
		t.Fatalf("query vector norm² %f", n)
	}
}

func TestLoadRejectsBadModels(t *testing.T) {
	t.Parallel()
	if _, err := Load(t.TempDir(), "x"); err == nil {
		t.Fatal("empty dir loaded")
	}
	for name, mutate := range map[string]func(dir string){
		"bad config": func(dir string) { _ = os.WriteFile(filepath.Join(dir, "config.json"), []byte("{"), 0o600) },
		"not bert":   func(dir string) { writeConfig(dir, func(c *Config) { c.ModelType = "gpt2" }) },
		"heads":      func(dir string) { writeConfig(dir, func(c *Config) { c.Heads = 5 }) },
		"shape":      func(dir string) { writeConfig(dir, func(c *Config) { c.Intermediate = 24 }) },
		"activation": func(dir string) { writeConfig(dir, func(c *Config) { c.HiddenAct = "relu" }) },
		"dimensions": func(dir string) { writeConfig(dir, func(c *Config) { c.Layers = 0 }) },
		"no vocab":   func(dir string) { _ = os.Remove(filepath.Join(dir, "vocab.txt")) },
		"no weights": func(dir string) { _ = os.Remove(filepath.Join(dir, "model.safetensors")) },
		"tiny file":  func(dir string) { _ = os.WriteFile(filepath.Join(dir, "model.safetensors"), []byte{1}, 0o600) },
		"bad header": func(dir string) {
			_ = os.WriteFile(filepath.Join(dir, "model.safetensors"), []byte{255, 0, 0, 0, 0, 0, 0, 0, '{'}, 0o600)
		},
		"bad json": func(dir string) {
			_ = os.WriteFile(filepath.Join(dir, "model.safetensors"), []byte{1, 0, 0, 0, 0, 0, 0, 0, '{'}, 0o600)
		},
		"missing eps": func(dir string) { writeConfig(dir, func(c *Config) { c.Eps = 0 }) }, // defaults, still loads
	} {
		dir := t.TempDir()
		writeTinyModel(t, dir, tinyConfig)
		mutate(dir)
		m, err := Load(dir, "x")
		if name == "missing eps" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			} else {
				_ = m.Close()
			}
			continue
		}
		if err == nil {
			_ = m.Close()
			t.Errorf("%s: loaded", name)
		}
	}
}

func writeConfig(dir string, f func(*Config)) {
	c := tinyConfig
	f(&c)
	b, _ := json.Marshal(c)
	_ = os.WriteFile(filepath.Join(dir, "config.json"), b, 0o600)
}

func TestWeightsValidation(t *testing.T) {
	t.Parallel()
	hdr := []byte(`{"a":{"dtype":"F16","shape":[1],"data_offsets":[0,2]},"b":{"dtype":"F32","shape":[2],"data_offsets":[0,4]},"c":{"dtype":"F32","shape":[0],"data_offsets":[0,0]},"d":{"dtype":"F32","shape":[1],"data_offsets":[1,5]},"e":"x"}`)
	if _, err := parseWeights(append(binary.LittleEndian.AppendUint64(nil, uint64(len(hdr))), hdr...)); err == nil {
		t.Fatal("bad tensor entry accepted")
	}
	hdr = hdr[:len(hdr)-len(`,"e":"x"}`)]
	hdr = append(hdr, '}')
	pad := (8 - (8+len(hdr))%8) % 8
	for range pad {
		hdr = append(hdr, ' ')
	}
	data := append(binary.LittleEndian.AppendUint64(nil, uint64(len(hdr))), hdr...)
	data = append(data, make([]byte, 8)...)
	w, err := parseWeights(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		shape []int
	}{{"a", []int{1}}, {"b", []int{2}}, {"b", []int{1}}, {"missing", nil}, {"d", []int{1}}} {
		if _, err := w.f32(c.name, c.shape...); err == nil {
			t.Errorf("f32(%s, %v) accepted", c.name, c.shape)
		}
	}
	if v, err := w.f32("c", 0); err != nil || len(v) != 0 {
		t.Fatalf("empty tensor: %v %v", v, err)
	}
	if err := w.close(); err != nil {
		t.Fatal(err)
	}
}

func TestKernelMatchesNaive(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(3, 4))
	for _, dims := range [][3]int{{1, 4, 1}, {5, 8, 7}, {9, 12, 33}, {4, 6, 16}, {13, 384, 40}} {
		T, I, O := dims[0], dims[1], dims[2]
		x, W, b := randVec(rng, T*I), randVec(rng, O*I), randVec(rng, O)
		for name, k := range map[string]func(y, x, W, b []float32, T, I, O, o0, o1 int){"kernel": kernel, "go": kernelGo} {
			y := make([]float32, T*O)
			k(y, x, W, b, T, I, O, 0, O)
			for tt := range T {
				for o := range O {
					want := float64(b[o])
					for i := range I {
						want += float64(x[tt*I+i]) * float64(W[o*I+i])
					}
					if math.Abs(float64(y[tt*O+o])-want) > 1e-3 {
						t.Fatalf("%s %v: y[%d,%d]=%f want %f", name, dims, tt, o, y[tt*O+o], want)
					}
				}
			}
		}
	}
}

func randVec(rng *rand.Rand, n int) []float32 {
	v := make([]float32, n)
	for i := range v {
		v[i] = float32(rng.NormFloat64())
	}
	return v
}

func TestNormalizeAndCosine(t *testing.T) {
	t.Parallel()
	if v := normalize([]float32{0, 0}); v[0] != 0 || v[1] != 0 {
		t.Fatal("zero vector")
	}
	a := normalize([]float32{3, 4, 0, 0, 1})
	if c := Cosine(a, a); math.Abs(float64(c)-1) > 1e-6 {
		t.Fatalf("cosine %f", c)
	}
}

func TestParallelSerialFallback(t *testing.T) {
	t.Parallel()
	var n int
	parallel(1, func(int) { n++ })
	if n != 1 {
		t.Fatal(n)
	}
}

func TestTruncateIDsKeepsSep(t *testing.T) {
	t.Parallel()
	ids := []int32{101, 1, 2, 3, 4, 5, 102}
	got := truncateIDs(ids, 4)
	if len(got) != 4 || got[0] != 101 || got[3] != 102 || got[2] != 2 {
		t.Fatalf("truncateIDs = %v", got)
	}
	if got := truncateIDs(ids, 10); len(got) != len(ids) {
		t.Fatalf("short input changed: %v", got)
	}
}

// TestVectorModelIDMatchesLoad guards the id that status and doctor count
// vectors under: it must equal what Load stores (v0.1.13 counted under the
// bare ModelID and reported 0 vectors).
func TestVectorModelIDMatchesLoad(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeTinyModel(t, dir, tinyConfig)
	m, err := Load(dir, ModelID)
	if err != nil {
		t.Fatal(err)
	}
	if m.ModelID() != VectorModelID {
		t.Fatalf("Load stores %q, status and doctor count %q", m.ModelID(), VectorModelID)
	}
}

func TestAnyPresent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if AnyPresent(dir, Files) {
		t.Fatal("empty dir reported present")
	}
	if err := os.WriteFile(filepath.Join(dir, Files[0].Name), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !AnyPresent(dir, Files) {
		t.Fatal("a wrong-sized file still counts as present")
	}
}
