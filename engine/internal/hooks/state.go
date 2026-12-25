package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/zbmowrey/strata/engine/internal/fsutil"
)

// SessionDir holds per-session hook state (gitignored).
const SessionDir = ".strata/session"

// State is the per-session hook state.
type State struct {
	Started      string           `json:"started,omitempty"`   // set by session-start: the state is authoritative
	Edited       []string         `json:"edited,omitempty"`    // paths seen by pre-edit (advisory once per path)
	Knowledge    []string         `json:"knowledge,omitempty"` // own work: knowledge paths this session wrote (docs/spec/14 §2)
	Files        map[string]Claim `json:"files,omitempty"`     // every file this session changed, for stop-stage attribution (docs/spec/06 §2.3)
	LastFindings string           `json:"last_findings,omitempty"`
	StopBlocks   int              `json:"stop_blocks,omitempty"`
	GateFailures int              `json:"gate_failures,omitempty"`
	CodeChanged  bool             `json:"code_changed,omitempty"`
	Captured     bool             `json:"captured,omitempty"`
	Nudged       bool             `json:"nudged,omitempty"`
	Corrections  bool             `json:"corrections,omitempty"`
	StrataSearch int              `json:"strata_search,omitempty"`
	StrataRun    int              `json:"strata_run,omitempty"`
	LastBlocking int              `json:"last_blocking"` // blocking findings of the last edit/stop gate run
}

var safeID = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// statePath returns the state file for a session id (sanitized).
func statePath(root, session string) string {
	if session == "" {
		session = "unknown"
	}
	return filepath.Join(root, filepath.FromSlash(SessionDir), safeID.ReplaceAllString(session, "_")+".json")
}

// LoadState returns a session's hook state (zero value when absent).
func LoadState(root, session string) *State { return loadState(root, session) }

// loadState reads a session's state (zero value when absent or unreadable).
func loadState(root, session string) *State {
	s, _ := readState(root, session)
	return s
}

// readState reads a session's state and reports whether it exists.
func readState(root, session string) (*State, bool) {
	s := &State{}
	raw, err := os.ReadFile(statePath(root, session)) //nolint:gosec // G304: sanitized engine-owned path
	if err != nil {
		return s, false
	}
	_ = json.Unmarshal(raw, s)
	return s, true
}

// OwnWork returns the knowledge paths a session wrote, as recorded by the
// post-edit and post-bash hooks; known is false when the session has no
// state (no session id, or hooks not wired), so callers fall back to the
// uncommitted files (docs/spec/14 §2).
func OwnWork(root, session string) (paths []string, known bool) {
	if session == "" {
		return nil, false
	}
	s, ok := readState(root, session)
	if !ok {
		return nil, false
	}
	return slices.Clone(s.Knowledge), true
}

// update loads, mutates and saves a session's state under a lock.
func update(root, session string, fn func(*State)) error {
	p := statePath(root, session)
	lock, err := fsutil.LockWait(p+".lock", 2e9)
	if err != nil {
		return fmt.Errorf("session state lock: %w", err)
	}
	defer func() { _ = lock.Unlock() }()
	s := loadState(root, session)
	fn(s)
	b, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("session state: %w", err)
	}
	return fsutil.WriteAtomic(p, b, 0o600)
}

// markKnowledge records knowledge paths as this session's own work.
func (s *State) markKnowledge(paths ...string) {
	for _, p := range paths {
		if !slices.Contains(s.Knowledge, p) {
			s.Knowledge = append(s.Knowledge, p)
		}
	}
	slices.Sort(s.Knowledge)
}

// markEdited records path and reports whether it was new this session.
func (s *State) markEdited(path string) bool {
	if slices.Contains(s.Edited, path) {
		return false
	}
	s.Edited = append(s.Edited, path)
	return true
}
