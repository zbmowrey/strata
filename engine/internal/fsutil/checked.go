package fsutil

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

// CheckSnapshot rejects missing or modified inputs. For an inbox item also
// require the original inode, even if a new capture has identical bytes.
func CheckSnapshot(path string, want []byte, original os.FileInfo) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("conflict checking %s: %w", path, err)
	}
	if !info.Mode().IsRegular() || (original != nil && !os.SameFile(info, original)) {
		return fmt.Errorf("conflict: %s was replaced", path)
	}
	got, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("conflict reading %s: %w", path, err)
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("conflict: %s changed, retry with the latest version", path)
	}
	return nil
}

// ReplaceChecked stages the new bytes first. Exchange keeps the displaced
// version available for verification even if an editor wins the last race.
func ReplaceChecked(path string, want, data []byte, original os.FileInfo) error {
	tmp, err := stage(path, data, 0o644)
	if err != nil {
		return err
	}
	if err := CheckSnapshot(path, want, original); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := exchange(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("conflict exchanging %s: %w", path, err)
	}
	if err := CheckSnapshot(tmp, want, original); err != nil {
		return fmt.Errorf("conflict at %s, displaced version preserved at %s: %w", path, tmp, err)
	}
	if err := os.Remove(tmp); err != nil {
		return fmt.Errorf("remove displaced file: %w", err)
	}
	return nil
}

// RemoveChecked claims the name before comparing. Restore by linking, never
// overwriting a concurrent recreation. A crash leaves a sibling recovery file.
func RemoveChecked(path string, want []byte, original os.FileInfo) error {
	if err := CheckSnapshot(path, want, original); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".claim-*")
	if err != nil {
		return fmt.Errorf("reserve claim: %w", err)
	}
	claim := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(claim)
		return fmt.Errorf("close claim: %w", err)
	}
	if err := os.Rename(path, claim); err != nil {
		_ = os.Remove(claim)
		return fmt.Errorf("conflict claiming %s: %w", path, err)
	}
	return finishClaim(path, claim, want, original)
}

func finishClaim(path, claim string, want []byte, original os.FileInfo) error {
	if err := CheckSnapshot(claim, want, original); err != nil {
		if restore := os.Link(claim, path); restore != nil {
			return fmt.Errorf("conflict at %s, original retained at %s: %w", path, claim, restore)
		}
		_ = os.Remove(claim)
		return fmt.Errorf("conflict filing %s: %w", path, err)
	}
	if err := os.Remove(claim); err != nil {
		return fmt.Errorf("discard claim: %w", err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return fmt.Errorf("conflict: check recreated inbox item %s", path)
	}
	return nil
}
