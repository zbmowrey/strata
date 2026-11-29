package garden

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
)

// LapsesFile records sessions that ended with write-time findings still
// blocking: the stop hook's loop guard gave up (docs/spec/14 §2). Local and
// gitignored, like the run history; garden debt counts the unresolved ones
// and the digest lists them.
const LapsesFile = ".strata/garden/lapses.jsonl"

// Lapse is one abandoned stop: the write-time rules (gate/rule) still
// blocking and the files they named.
type Lapse struct {
	At      string   `json:"at"` // RFC 3339, UTC
	Session string   `json:"session"`
	Rules   []string `json:"rules"`
	Paths   []string `json:"paths"`
}

// AppendLapse adds one line to the lapses file of the instance at root.
func AppendLapse(root string, l Lapse) error {
	slices.Sort(l.Rules)
	l.Rules = slices.Compact(l.Rules)
	slices.Sort(l.Paths)
	l.Paths = slices.Compact(l.Paths)
	b, err := json.Marshal(l)
	if err != nil {
		return fmt.Errorf("garden lapses: %w", err)
	}
	return appendLine(filepath.Join(root, filepath.FromSlash(LapsesFile)), b)
}

// appendLine appends one JSON line to an engine-owned local file.
func appendLine(p string, line []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return fmt.Errorf("garden: %w", err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // G304: engine-owned local state
	if err != nil {
		return fmt.Errorf("garden: %w", err)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("garden: %w", err)
	}
	return f.Close() //nolint:wrapcheck // close of an append-only file
}

// ReadLapses returns every recorded lapse in file order; a missing file is
// empty and malformed lines are skipped (the file is advisory).
func ReadLapses(root string) ([]Lapse, error) {
	f, err := os.Open(filepath.Join(root, filepath.FromSlash(LapsesFile))) //nolint:gosec // G304: engine-owned local state
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("garden lapses: %w", err)
	}
	defer func() { _ = f.Close() }()
	var out []Lapse
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var l Lapse
		if json.Unmarshal(sc.Bytes(), &l) == nil && l.At != "" {
			out = append(out, l)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("garden lapses: %w", err)
	}
	return out, nil
}

// UnresolvedLapses returns the lapses recorded since the last finished garden
// run started: that run planned against the tree those earlier sessions
// left, so its lapse-class tasks (file-inbox, fix-orphan, …) covered them.
func UnresolvedLapses(inst *config.Instance) ([]Lapse, error) {
	hist, err := ReadHistory(inst)
	if err != nil {
		return nil, err
	}
	return lapsesSince(inst.Root, lastFinishedStart(hist), time.Time{})
}

// lapsesSince returns the lapses after since and, unless until is zero, not
// after until.
func lapsesSince(root string, since, until time.Time) ([]Lapse, error) {
	all, err := ReadLapses(root)
	if err != nil {
		return nil, err
	}
	var out []Lapse
	for _, l := range all {
		if t, err := time.Parse(time.RFC3339, l.At); err == nil && t.After(since) && (until.IsZero() || !t.After(until)) {
			out = append(out, l)
		}
	}
	return out, nil
}
