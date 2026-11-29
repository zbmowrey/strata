package embed

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"unsafe"
)

// maxHeader bounds the safetensors JSON header (the real one is ~20 KB).
const maxHeader = 16 << 20

type tensorInfo struct {
	Dtype   string `json:"dtype"`
	Shape   []int  `json:"shape"`
	Offsets [2]int `json:"data_offsets"`
}

// weights is a read-only F32 view over a safetensors file, memory-mapped
// where the platform allows (the pages stay shared and clean).
type weights struct {
	tensors map[string]tensorInfo
	release func() error
	data    []byte
	base    int
}

// openWeights maps a safetensors file and parses its header.
func openWeights(path string) (*weights, error) {
	f, err := os.Open(path) //nolint:gosec // G304: weights inside the verified model directory
	if err != nil {
		return nil, fmt.Errorf("open weights: %w", err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat weights: %w", err)
	}
	if st.Size() < 8 || st.Size() > 1<<34 {
		return nil, fmt.Errorf("weights: implausible size %d", st.Size())
	}
	data, release, err := mapFile(f, int(st.Size()))
	if err != nil {
		return nil, fmt.Errorf("map weights: %w", err)
	}
	w, err := parseWeights(data)
	if err != nil {
		_ = release()
		return nil, err
	}
	w.release = release
	return w, nil
}

// parseWeights reads the header of a safetensors image.
func parseWeights(data []byte) (*weights, error) {
	hlen := binary.LittleEndian.Uint64(data[:8])
	if hlen > maxHeader {
		return nil, fmt.Errorf("weights: bad header length %d", hlen)
	}
	n := int(hlen)
	if n > len(data)-8 {
		return nil, fmt.Errorf("weights: bad header length %d", n)
	}
	raw := map[string]json.RawMessage{}
	if err := json.Unmarshal(data[8:8+n], &raw); err != nil {
		return nil, fmt.Errorf("weights header: %w", err)
	}
	w := &weights{data: data, base: 8 + n, tensors: make(map[string]tensorInfo, len(raw))}
	for k, v := range raw {
		if k == "__metadata__" {
			continue
		}
		var ti tensorInfo
		if err := json.Unmarshal(v, &ti); err != nil {
			return nil, fmt.Errorf("weights header %s: %w", k, err)
		}
		w.tensors[k] = ti
	}
	return w, nil
}

func (w *weights) close() error {
	if w.release == nil {
		return nil
	}
	err := w.release()
	w.release, w.data = nil, nil
	return err
}

// f32 returns tensor name as a float32 slice over the mapped file, checking
// dtype, shape, bounds and alignment.
func (w *weights) f32(name string, shape ...int) ([]float32, error) {
	ti, ok := w.tensors[name]
	if !ok {
		return nil, fmt.Errorf("weights: missing tensor %s", name)
	}
	if ti.Dtype != "F32" {
		return nil, fmt.Errorf("weights: tensor %s is %s, want F32", name, ti.Dtype)
	}
	if !slices.Equal(ti.Shape, shape) {
		return nil, fmt.Errorf("weights: tensor %s has shape %v, want %v", name, ti.Shape, shape)
	}
	want := 4
	for _, d := range shape {
		want *= d
	}
	a, b := w.base+ti.Offsets[0], w.base+ti.Offsets[1]
	if ti.Offsets[0] < 0 || b-a != want || b > len(w.data) {
		return nil, fmt.Errorf("weights: tensor %s has bad offsets %v", name, ti.Offsets)
	}
	if want == 0 {
		return []float32{}, nil
	}
	p := unsafe.Pointer(&w.data[a]) //nolint:gosec // G103: reinterpreting the mapped little-endian F32 data in place
	if uintptr(p)%4 != 0 {
		return nil, fmt.Errorf("weights: tensor %s is not 4-byte aligned", name)
	}
	return unsafe.Slice((*float32)(p), want/4), nil //nolint:gosec // G103: a float32 view of the checked range above
}
