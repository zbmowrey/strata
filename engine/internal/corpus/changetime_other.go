//go:build !darwin && !linux

package corpus

import "os"

// ChangeNS reports 0: the inode change time is not read on this platform.
func ChangeNS(os.FileInfo) int64 { return 0 }
