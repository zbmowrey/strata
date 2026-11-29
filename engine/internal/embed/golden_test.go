package embed

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

type goldenCase struct {
	Text string    `json:"text"`
	IDs  []int32   `json:"ids"`
	Vec  []float32 `json:"vec"`
}

// TestGoldenVectors compares the encoder with an fp64 numpy reference
// (testdata/reference.json, from know-bench gobert/ref/reference.py) when
// the pinned model is installed; it never downloads.
func TestGoldenVectors(t *testing.T) {
	t.Parallel()
	dir, err := DefaultDir()
	if err != nil {
		t.Skip(err)
	}
	if st := Stat(dir, Files); !st.Installed {
		t.Skipf("model not installed in %s (strata embed install)", dir)
	}
	raw, err := os.ReadFile("testdata/reference.json")
	if err != nil {
		t.Fatal(err)
	}
	var ref struct {
		Cases []goldenCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &ref); err != nil {
		t.Fatal(err)
	}
	m, err := Load(dir, ModelID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	for _, c := range ref.Cases {
		if ids := m.Tokenizer().Encode(c.Text); !slices.Equal(ids, c.IDs) {
			t.Errorf("%q: ids %v, want %v", c.Text, ids, c.IDs)
		}
		if cos := Cosine(m.Embed(c.Text), normalize(c.Vec)); cos < 0.9999 {
			t.Errorf("%q: cosine %.6f < 0.9999", c.Text, cos)
		}
	}
}
