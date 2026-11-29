package embed

import (
	"runtime"

	"golang.org/x/sys/unix"
)

// defaultWorkers is the performance-core count on Apple silicon (spinning on
// efficiency cores adds jitter), else GOMAXPROCS.
func defaultWorkers() int {
	if n, err := unix.SysctlUint32("hw.perflevel0.physicalcpu"); err == nil && n > 0 {
		return min(int(n), runtime.GOMAXPROCS(0))
	}
	return runtime.GOMAXPROCS(0)
}
