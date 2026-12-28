package fsutil

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func exchange(a, b string) error {
	if err := unix.RenamexNp(a, b, unix.RENAME_SWAP); err != nil {
		return fmt.Errorf("atomic exchange: %w", err)
	}
	return nil
}
