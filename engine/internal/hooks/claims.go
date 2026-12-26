package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/telemetry"
)

// Claim is a file the session changed, with the file's fingerprint right
// after that change. A claim is current while the fingerprint still matches:
// then this session wrote the file last (docs/spec/06-gates.md §2.3).
type Claim struct {
	FP  string `json:"fp,omitempty"`
	Via string `json:"via"` // edit (Edit/Write/MultiEdit/NotebookEdit) or bash (the pre/post-bash delta)
}

// Claim channels.
const (
	ViaEdit = "edit"
	ViaBash = "bash"
)

// claim records path as changed by this session, fingerprint fp, via via.
func (s *State) claim(path, fp, via string) {
	if s.Files == nil {
		s.Files = map[string]Claim{}
	}
	s.Files[path] = Claim{FP: fp, Via: via}
}

// claimed reports whether the session ever changed path: a file claim, or
// the older edited and own-knowledge lists.
func (s *State) claimed(path string) bool {
	_, ok := s.Files[path]
	return ok || slices.Contains(s.Edited, path) || slices.Contains(s.Knowledge, path)
}

// Fingerprint is a regular file's "size:mtime-ns", "" when it does not exist.
func Fingerprint(root, rel string) string {
	fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
}

// snapshot fingerprints every file that differs from HEAD or is untracked
// and not ignored: the files the stop stage checks. git runs without
// optional locks, so it never contends with another session's commit.
func snapshot(ctx context.Context, root string) (map[string]string, error) {
	cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "-C", root, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames") //nolint:gosec // G204: fixed git arguments
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	snap := map[string]string{}
	for _, e := range bytes.Split(out, []byte{0}) {
		if len(e) <= 3 {
			continue
		}
		rel := string(e[3:])
		if fp := Fingerprint(root, rel); fp != "" {
			snap[rel] = fp
		}
	}
	return snap, nil
}

// snapPath is where pre-bash leaves a command's snapshot for post-bash.
func snapPath(root, session, key string) string {
	return filepath.Join(root, filepath.FromSlash(SessionDir), safeID.ReplaceAllString(session, "_")+".bash", safeID.ReplaceAllString(key, "_")+".json")
}

// bashKey pairs a command's pre-bash and post-bash calls: the tool use id,
// else the command's hash.
func (h *handler) bashKey() string {
	if h.in.ToolUseID != "" {
		return h.in.ToolUseID
	}
	return "cmd-" + CommandHash(h.in.BashCommand())
}

// preBash snapshots the changed files before a Bash command runs, so that
// post-bash can attribute what the command changed to this session. Silent;
// outside a git work tree it does nothing.
func (h *handler) preBash() (outcome, error) {
	if msg := h.bashGuard(); msg != "" {
		return outcome{stderr: msg + "\n", code: 2, label: labelBlocked}, nil
	}
	if h.in.SessionID == "" {
		return outcome{label: "skipped"}, nil
	}
	snap, err := snapshot(h.ctx, h.inst.Root)
	if err != nil {
		return outcome{label: "skipped"}, nil //nolint:nilerr // no git work tree: nothing to attribute, by design
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return outcome{}, fmt.Errorf("pre-bash snapshot: %w", err)
	}
	p := snapPath(h.inst.Root, h.in.SessionID, h.bashKey())
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return outcome{}, fmt.Errorf("pre-bash snapshot: %w", err)
	}
	if err := fsutil.WriteAtomic(p, b, 0o600); err != nil {
		return outcome{}, fmt.Errorf("pre-bash snapshot: %w", err)
	}
	return outcome{label: "ok"}, nil
}

// bashChanges returns the files whose fingerprint changed while the command
// ran (new files included), with their fingerprint now. A file whose current
// fingerprint is another session's edit claim was written by that session's
// Edit during this command, not by it, and is left out. Without a snapshot
// (pre-bash not wired, or it failed) nothing is attributed.
func (h *handler) bashChanges() map[string]string {
	if h.in.SessionID == "" {
		return nil
	}
	p := snapPath(h.inst.Root, h.in.SessionID, h.bashKey())
	raw, err := os.ReadFile(p) //nolint:gosec // G304: sanitized engine-owned path
	if err != nil {
		return nil
	}
	_ = os.Remove(p)
	var before map[string]string
	if json.Unmarshal(raw, &before) != nil {
		return nil
	}
	after, err := snapshot(h.ctx, h.inst.Root)
	if err != nil {
		return nil
	}
	changed := map[string]string{}
	for rel, fp := range after {
		if before[rel] != fp {
			changed[rel] = fp
		}
	}
	if len(changed) > 0 {
		eachOther(h.inst.Root, h.in.SessionID, func(_ string, s *State, _ os.FileInfo) {
			for rel, c := range s.Files {
				if c.Via == ViaEdit && c.FP != "" && changed[rel] == c.FP {
					delete(changed, rel)
				}
			}
		})
	}
	return changed
}

// eachOther calls fn for every other session's state, in file-name order.
func eachOther(root, session string, fn func(id string, s *State, info os.FileInfo)) {
	dir := filepath.Join(root, filepath.FromSlash(SessionDir))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	self := filepath.Base(statePath(root, session))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") || name == self {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // G304: engine-owned session directory
		if err != nil {
			continue
		}
		s := &State{}
		if json.Unmarshal(raw, s) != nil {
			continue
		}
		fn(strings.TrimSuffix(name, ".json"), s, info)
	}
}

// A Bash snapshot can pick up unrelated concurrent writes. Only a current
// claim by another session can displace a stale Bash observation at stop.
// Preserve direct edits, own knowledge and ambiguous simultaneous claims.
func (s *State) ownsAtStop(rel, current string) bool {
	c, ok := s.Files[rel]
	if ok && c.Via == ViaBash && c.FP != "" && c.FP != current {
		return slices.Contains(s.Edited, rel) || slices.Contains(s.Knowledge, rel)
	}
	return s.claimed(rel)
}

// NotYours maps files currently claimed only by other sessions to a
// claimant's id: the stop stage reports findings on
// these files as advisory (docs/spec/06-gates.md §2.3). A claim counts while
// it is current: its fingerprint still matches the file or, for a state
// written before claims carried fingerprints, the file was last written no
// later than that state was saved. A file nobody holds a current claim on
// is absent, so its findings keep blocking every session.
func NotYours(root, session string) map[string]string {
	out := map[string]string{}
	if session == "" {
		return out
	}
	mine := loadState(root, session)
	eachOther(root, session, func(id string, s *State, info os.FileInfo) {
		for rel, c := range s.Files {
			if c.FP != "" && c.FP == Fingerprint(root, rel) && !mine.ownsAtStop(rel, c.FP) {
				out[rel] = id
			}
		}
		for _, rel := range append(slices.Clone(s.Edited), s.Knowledge...) {
			if _, ok := s.Files[rel]; ok || mine.claimed(rel) {
				continue
			}
			fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
			if err == nil && fi.Mode().IsRegular() && !fi.ModTime().After(info.ModTime()) {
				out[rel] = id
			}
		}
	})
	return out
}

// EditsByOthers returns a lookup for one script run, called before the script
// starts: it names the other session that surely wrote a path since then, ""
// when none did (docs/spec/04-scriptorium.md §4.1). Sure means an Edit/Write
// claim whose fingerprint still fits, on a file last written since this call,
// held by a session that ran at this call: it had state, and it neither started
// nor resumed since (then it may be the script's own child). A Bash claim is
// not enough: a before/after comparison may have caught the script's write.
// It is nil, so nothing is excused, when the running session is unknown or has
// no state, or when telemetry, which records the starts, is off.
func EditsByOthers(inst *config.Instance, session string) func(rel string) string {
	root := inst.Root
	if session == "" || !inst.Config.Telemetry.Enabled {
		return nil
	}
	if _, ok := readState(root, session); !ok {
		return nil
	}
	start := time.Now()
	known := sessionIDs(root)
	var mine *State
	claims := sync.OnceValue(func() map[string]map[string]string {
		mine = loadState(root, session)
		recs, err := telemetry.Read(inst, start, "hook")
		if err != nil {
			return nil
		}
		for _, r := range recs {
			if r.Str("hook") == sessionStart {
				delete(known, safeID.ReplaceAllString(r.Session, "_"))
			}
		}
		return editClaims(root, session, known)
	})
	return func(rel string) string {
		by := claims()[rel]
		if by == nil || mine.claimed(rel) {
			return ""
		}
		fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || !fi.Mode().IsRegular() || fi.ModTime().Before(start) {
			return ""
		}
		return by[Fingerprint(root, rel)]
	}
}

// sessionIDs returns the ids that have a state file now.
func sessionIDs(root string) map[string]bool {
	ids := map[string]bool{}
	entries, _ := os.ReadDir(filepath.Join(root, filepath.FromSlash(SessionDir))) // unreadable: no session is known
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok {
			ids[id] = true
		}
	}
	delete(ids, "unknown") // shared by every hook call without a session id
	return ids
}

// editClaims returns the Edit/Write claims of the known other sessions:
// path → fingerprint → session.
func editClaims(root, session string, known map[string]bool) map[string]map[string]string {
	out := map[string]map[string]string{}
	eachOther(root, session, func(id string, s *State, _ os.FileInfo) {
		if !known[id] {
			return
		}
		for rel, c := range s.Files {
			if c.Via != ViaEdit || c.FP == "" {
				continue
			}
			if out[rel] == nil {
				out[rel] = map[string]string{}
			}
			out[rel][c.FP] = id
		}
	})
	return out
}
