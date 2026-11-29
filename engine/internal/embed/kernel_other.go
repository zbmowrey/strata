//go:build !arm64

package embed

// kernel computes output rows [o0, o1) with the pure-Go kernel.
func kernel(y, x, wt, b []float32, nTok, nIn, nOut, o0, o1 int) {
	kernelGo(y, x, wt, b, nTok, nIn, nOut, o0, o1)
}
