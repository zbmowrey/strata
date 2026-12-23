package corpus

import (
	"os"
	"syscall"
)

// ChangeNS is the inode change time of a portable stat.
func ChangeNS(info os.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Ctim.Nano()
	}
	return 0
}
