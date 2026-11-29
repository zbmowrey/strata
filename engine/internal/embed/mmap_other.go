//go:build !unix

package embed

import (
	"fmt"
	"io"
	"os"
	"unsafe"
)

// mapFile reads f into a 4-byte-aligned buffer (no mmap on this platform).
func mapFile(f *os.File, size int) ([]byte, func() error, error) {
	words := make([]uint32, (size+3)/4)
	data := unsafe.Slice((*byte)(unsafe.Pointer(&words[0])), size) //nolint:gosec // G103: byte view of an aligned buffer
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, nil, fmt.Errorf("read weights: %w", err)
	}
	return data, func() error { return nil }, nil
}
