package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/version"
)

// FormatFile holds the format number of an instance's notes, under Dir. An
// instance without the file is in format 1 (docs/spec/02-knowledge.md §12).
const FormatFile = "format"

// KnownFormat is the newest note format this release reads and writes.
const KnownFormat = 1

const formatHint = "install a newer release: go install github.com/zbmowrey/strata/engine/cmd/strata@latest"

// CheckFormat refuses an instance whose notes are in a format this release
// does not know, and one whose format file is damaged. No file is format 1.
func CheckFormat(root string) error {
	p := filepath.Join(root, Dir, FormatFile)
	raw, err := os.ReadFile(p) //nolint:gosec // G304: the instance's own format file
	if errors.Is(err, os.ErrNotExist) {
		if _, lerr := os.Lstat(p); errors.Is(lerr, os.ErrNotExist) {
			return nil
		}
	}
	if err != nil {
		return fail.Wrap(fail.Format, "restore it from git", fmt.Errorf("read %s/%s: %w", Dir, FormatFile, err))
	}
	return ParseFormat(raw)
}

// ParseFormat checks the content of a format file.
func ParseFormat(raw []byte) error {
	s := strings.TrimSpace(string(raw))
	n, err := strconv.Atoi(s)
	switch {
	case err != nil || n < 1 || strconv.Itoa(n) != s:
		return fail.New(fail.Format, "restore it from git; it holds one whole number", "%s/%s is damaged: %.40q is not a format number", Dir, FormatFile, s)
	case n > KnownFormat:
		return fail.New(fail.Format, formatHint, "the notes are in format %d (%s/%s), but strata %s knows only up to format %d: a newer release is needed",
			n, Dir, FormatFile, version.Current(), KnownFormat)
	}
	return nil
}
