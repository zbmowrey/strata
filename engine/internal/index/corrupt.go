package index

import (
	"context"
	"strings"
)

// IsCorrupt reports whether err is SQLite reporting a damaged database file
// (SQLITE_CORRUPT or SQLITE_NOTADB). The index is disposable, so callers
// rebuild it from the markdown and retry (know R-16 S-3).
func IsCorrupt(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "database disk image is malformed") || strings.Contains(msg, "file is not a database")
}

// Healed runs fn; if it fails because the index is corrupt, it rebuilds the
// index once and runs fn again. It reports whether a rebuild happened.
func (ix *Index) Healed(ctx context.Context, fn func() error) (bool, error) {
	err := fn()
	if !IsCorrupt(err) {
		return false, err
	}
	if _, rerr := ix.Rebuild(ctx); rerr != nil {
		return true, rerr
	}
	ix.Events = append(ix.Events, "recover: corrupt index rebuilt")
	return true, fn()
}
