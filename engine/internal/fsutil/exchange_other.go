//go:build !darwin && !linux

package fsutil

import (
	"fmt"
	"os"
	"path/filepath"
)

// Without atomic exchange, claim the old name and publish exclusively.
// A reader may briefly see no file. Never replace a concurrent recreation.
func exchange(tmp, path string) error {
	dir, err := os.MkdirTemp(filepath.Dir(path), ".exchange-*")
	if err != nil {
		return fmt.Errorf("reserve exchange: %w", err)
	}
	defer func() { _ = os.Remove(dir) }()
	old := filepath.Join(dir, "original")
	if err := os.Rename(path, old); err != nil {
		return fmt.Errorf("claim original: %w", err)
	}
	if err := os.Link(tmp, path); err != nil {
		if restore := os.Link(old, path); restore != nil {
			return fmt.Errorf("original kept at %s: %w", old, restore)
		}
		_ = os.Remove(old)
		return fmt.Errorf("publish replacement: %w", err)
	}
	if err := os.Rename(old, tmp); err != nil {
		return fmt.Errorf("displaced version kept at %s: %w", old, err)
	}
	return nil
}

func renameExclusive(_, _ string) error {
	return fmt.Errorf("exclusive rename: %w", os.ErrInvalid)
}
