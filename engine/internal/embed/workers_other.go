//go:build !darwin

package embed

import "runtime"

// defaultWorkers is GOMAXPROCS.
func defaultWorkers() int { return runtime.GOMAXPROCS(0) }
