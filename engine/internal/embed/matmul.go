package embed

import "math"

// chunkRows is the number of output rows per parallel work item.
const chunkRows = 16

// linJob is y[T×O] = x[T×I] · Wᵀ + b with W in PyTorch layout [O×I]; gelu
// applies exact (erf) GELU to the result.
type linJob struct {
	y, x, w, b []float32
	in, out    int
	gelu       bool
}

// linear runs several linears over the same T tokens in one parallel
// section (Q, K and V share one). GELU runs inside the workers, per chunk.
func linear(nTok int, jobs ...linJob) {
	type chunk struct{ j, o0, o1 int }
	var cs []chunk
	for j, jb := range jobs {
		for o := 0; o < jb.out; o += chunkRows {
			cs = append(cs, chunk{j, o, min(o+chunkRows, jb.out)})
		}
	}
	parallel(len(cs), func(i int) {
		c := cs[i]
		jb := jobs[c.j]
		kernel(jb.y, jb.x, jb.w, jb.b, nTok, jb.in, jb.out, c.o0, c.o1)
		if jb.gelu {
			for t := range nTok {
				r := jb.y[t*jb.out+c.o0 : t*jb.out+c.o1]
				for k, v := range r {
					r[k] = float32(0.5 * float64(v) * (1 + math.Erf(float64(v)/math.Sqrt2)))
				}
			}
		}
	})
}

// dot4 is a dot product with four independent accumulators.
func dot4(a, w []float32) float32 {
	a = a[:len(w)]
	var s0, s1, s2, s3 float32
	k := 0
	for ; k+4 <= len(w); k += 4 {
		s0 += a[k] * w[k]
		s1 += a[k+1] * w[k+1]
		s2 += a[k+2] * w[k+2]
		s3 += a[k+3] * w[k+3]
	}
	for ; k < len(w); k++ {
		s0 += a[k] * w[k]
	}
	return (s0 + s1) + (s2 + s3)
}

// kernelGo computes output rows [o0, o1) for all T tokens: 4 tokens × 2 rows
// per step (8 accumulators; 6 loads feed 8 multiply-adds), dot4 on the edges.
func kernelGo(y, x, wt, b []float32, nTok, nIn, nOut, o0, o1 int) {
	o := o0
	for ; o+2 <= o1; o += 2 {
		w0 := wt[o*nIn : (o+1)*nIn]
		w1 := wt[(o+1)*nIn : (o+2)*nIn]
		t := 0
		for ; t+4 <= nTok; t += 4 {
			s := block4x2(x[t*nIn:(t+4)*nIn], w0, w1, nIn)
			for tt := range 4 {
				y[(t+tt)*nOut+o] = s[tt] + b[o]
				y[(t+tt)*nOut+o+1] = s[4+tt] + b[o+1]
			}
		}
		for ; t < nTok; t++ {
			xr := x[t*nIn : (t+1)*nIn]
			y[t*nOut+o] = dot4(xr, w0) + b[o]
			y[t*nOut+o+1] = dot4(xr, w1) + b[o+1]
		}
	}
	for ; o < o1; o++ {
		for t := range nTok {
			y[t*nOut+o] = dot4(x[t*nIn:(t+1)*nIn], wt[o*nIn:(o+1)*nIn]) + b[o]
		}
	}
}

// block4x2 returns the 8 dot products of 4 consecutive x rows (each of
// length I) with w0 (s[0:4]) and w1 (s[4:8]).
func block4x2(x, w0, w1 []float32, nIn int) [8]float32 {
	a0, a1, a2, a3 := x[:nIn], x[nIn:2*nIn], x[2*nIn:3*nIn], x[3*nIn:4*nIn]
	w1 = w1[:len(w0)]
	a0, a1, a2, a3 = a0[:len(w0)], a1[:len(w0)], a2[:len(w0)], a3[:len(w0)]
	var s00, s10, s20, s30, s01, s11, s21, s31 float32
	for k, u := range w0 {
		v := w1[k]
		x0, x1, x2, x3 := a0[k], a1[k], a2[k], a3[k]
		s00 += x0 * u
		s10 += x1 * u
		s20 += x2 * u
		s30 += x3 * u
		s01 += x0 * v
		s11 += x1 * v
		s21 += x2 * v
		s31 += x3 * v
	}
	return [8]float32{s00, s10, s20, s30, s01, s11, s21, s31}
}
