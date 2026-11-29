package embed

import "math"

// headScratch holds one attention head's buffers. Both attention products
// run through the matmul kernel: scores = Q·Kᵀ (K as the weight rows) and
// context = P·V (Vᵀ as the weight rows). The key axis is padded to a
// multiple of 4 with zeros so the NEON kernel applies to P·V.
type headScratch struct {
	q, k, vt, p, c, zero []float32
	tp                   int
}

func newHeadScratch(nTok, d int) headScratch {
	tp := (nTok + 3) &^ 3
	return headScratch{
		tp: tp, q: make([]float32, nTok*d), k: make([]float32, tp*d), vt: make([]float32, d*tp),
		p: make([]float32, nTok*tp), c: make([]float32, nTok*d), zero: make([]float32, max(tp, d)),
	}
}

// attention computes scaled dot-product self-attention, one head per task.
func (m *Model) attention(s *scratch) {
	hid, nTok := m.cfg.Hidden, s.nTok
	d := hid / m.cfg.Heads
	scale := float32(1 / math.Sqrt(float64(d)))
	parallel(m.cfg.Heads, func(hd int) {
		hs := &s.heads[hd]
		off := hd * d
		for t := range nTok {
			copy(hs.q[t*d:(t+1)*d], s.q[t*hid+off:t*hid+off+d])
			copy(hs.k[t*d:(t+1)*d], s.k[t*hid+off:t*hid+off+d])
			for j := range d {
				hs.vt[j*hs.tp+t] = s.v[t*hid+off+j]
			}
		}
		kernel(hs.p, hs.q, hs.k, hs.zero, nTok, d, hs.tp, 0, hs.tp)
		for i := range nTok {
			softmax(hs.p[i*hs.tp:i*hs.tp+nTok], scale)
			clear(hs.p[i*hs.tp+nTok : (i+1)*hs.tp])
		}
		kernel(hs.c, hs.p, hs.vt, hs.zero, nTok, hs.tp, d, 0, d)
		for t := range nTok {
			copy(s.ctx[t*hid+off:t*hid+off+d], hs.c[t*d:(t+1)*d])
		}
	})
}

// softmax replaces raw scores by softmax(scale·scores) in place.
func softmax(r []float32, scale float32) {
	mx := float32(math.Inf(-1))
	for j := range r {
		r[j] *= scale
		mx = max(mx, r[j])
	}
	var sum float32
	for j, v := range r {
		e := float32(math.Exp(float64(v - mx)))
		r[j] = e
		sum += e
	}
	inv := 1 / sum
	for j := range r {
		r[j] *= inv
	}
}
