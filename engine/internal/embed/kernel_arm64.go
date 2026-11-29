package embed

// t4o4neon accumulates acc[o*4+t] += a_t[k:k+4] * w_o[k:k+4] over n floats
// (n a positive multiple of 4) into 16 NEON vectors stored in out; the lane
// sums are done in Go. Implemented in kernel_arm64.s (Go assembler; no cgo).
//
//go:noescape
func t4o4neon(a0, a1, a2, a3, w0, w1, w2, w3 *float32, n int, out *[64]float32)

// kernel computes output rows [o0, o1): 4 tokens × 4 rows per NEON step,
// the pure-Go kernel on the edges.
func kernel(y, x, wt, b []float32, nTok, nIn, nOut, o0, o1 int) {
	if nIn%4 != 0 || nIn == 0 {
		kernelGo(y, x, wt, b, nTok, nIn, nOut, o0, o1)
		return
	}
	var acc [64]float32
	o := o0
	for ; o+4 <= o1; o += 4 {
		t := 0
		for ; t+4 <= nTok; t += 4 {
			t4o4neon(&x[t*nIn], &x[(t+1)*nIn], &x[(t+2)*nIn], &x[(t+3)*nIn],
				&wt[o*nIn], &wt[(o+1)*nIn], &wt[(o+2)*nIn], &wt[(o+3)*nIn], nIn, &acc)
			for oo := range 4 {
				for tt := range 4 {
					v := acc[(oo*4+tt)*4 : (oo*4+tt)*4+4]
					y[(t+tt)*nOut+o+oo] = (v[0] + v[1]) + (v[2] + v[3]) + b[o+oo]
				}
			}
		}
		for ; t < nTok; t++ {
			xr := x[t*nIn : (t+1)*nIn]
			for oo := range 4 {
				y[t*nOut+o+oo] = dot4(xr, wt[(o+oo)*nIn:(o+oo+1)*nIn]) + b[o+oo]
			}
		}
	}
	if o < o1 {
		kernelGo(y, x, wt, b, nTok, nIn, nOut, o, o1)
	}
}
