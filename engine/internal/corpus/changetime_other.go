//go:build !darwin && !linux

package corpus

import "os"

// changeNS reports 0: the inode change time is not read on this platform.
func changeNS(os.FileInfo) int64 { return 0 }
