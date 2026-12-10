package telemetry

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
)

// JoinWindow is how far back a show looks for the search that listed an id.
const JoinWindow = 24 * time.Hour

// MoreIDsMax caps the listed ids a search event keeps beyond its top ids.
const MoreIDsMax = 45

// How a show was joined to a search.
const (
	HowFlag    = "flag"    // strata show --q <qid>
	HowEnv     = "env"     // STRATA_QID
	HowSession = "session" // the latest search of the session that listed the id
)

// From joins one shown id to the search that listed it.
type From struct {
	ID   string `json:"id"`
	QID  string `json:"qid"`
	How  string `json:"how"`
	Rank int    `json:"rank"` // 1-based place in that search's listing; 0: not in it
}

// joinSearch is the part of a search event the join reads.
type joinSearch struct {
	TS      string   `json:"ts"`
	QID     string   `json:"qid"`
	Session string   `json:"session"`
	TopIDs  []string `json:"top_ids"`
	MoreIDs []string `json:"more_ids"`
}

func (s joinSearch) rank(id string) int {
	base := baseID(id)
	for i, t := range s.TopIDs {
		if t == id || t == base {
			return i + 1
		}
	}
	for i, t := range s.MoreIDs {
		if t == id || t == base {
			return len(s.TopIDs) + i + 1
		}
	}
	return 0
}

// JoinDir holds one small file per session with the ids its recent searches
// listed, relative to the instance root. It is a cache for Join: the daily
// event files stay the record. Prune removes files idle for JoinWindow.
const JoinDir = Dir + "/join"

// joinTail is how much of a session's file Join reads: its latest searches
// (several hundred), so a show stays fast however long the session is.
const joinTail = 256 << 10

func joinPath(root, session string) string {
	sum := sha256.Sum256([]byte(session))
	return filepath.Join(root, filepath.FromSlash(JoinDir), hex.EncodeToString(sum[:8])+".jsonl")
}

// RememberSearch notes what a search listed, for the shows that follow in
// the same session. Nothing is kept without a session id (unrelated commands
// would share one file) or with telemetry off.
func RememberSearch(inst *config.Instance, session string, at time.Time, qid string, top, more []string) error {
	if !inst.Config.Telemetry.Enabled || session == "" || qid == "" {
		return nil
	}
	line, err := json.Marshal(joinSearch{TS: at.UTC().Format(time.RFC3339Nano), QID: qid, Session: session, TopIDs: top, MoreIDs: more})
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	path := joinPath(inst.Root, session)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: engine-chosen path under .strata/
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	_, werr := f.Write(append(line, '\n'))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("telemetry: %w", werr)
	}
	return nil
}

// readTail returns the last limit bytes of a file, from the start of a line.
func readTail(path string, limit int64) []byte {
	f, err := os.Open(path) //nolint:gosec // G304: engine-chosen path under .strata/
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	if st, err := f.Stat(); err == nil && st.Size() > limit {
		if _, err := f.Seek(-limit, io.SeekEnd); err != nil {
			return nil
		}
		raw, _ := io.ReadAll(f)
		if i := bytes.IndexByte(raw, '\n'); i >= 0 {
			return raw[i+1:]
		}
		return nil
	}
	raw, _ := io.ReadAll(f)
	return raw
}

// pruneJoin removes the session files no search has touched for JoinWindow.
func pruneJoin(root string, now time.Time) {
	paths, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(JoinDir), "*.jsonl"))
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && now.Sub(st.ModTime()) > JoinWindow {
			_ = os.Remove(p)
		}
	}
}

// Join resolves each shown id to a search, so the caller passes nothing:
// the search named by explicit (how says where it came from) when one is
// given, otherwise the latest search of the same session within JoinWindow
// that listed the id. Ids no search listed are left out. With an empty
// session only an explicit id is used: unrelated commands share "". The
// session's searches come from its file under JoinDir; an explicit id that
// is not there is looked up in the daily event files of the window.
func Join(inst *config.Instance, session string, ids []string, explicit, how string, now time.Time) []From {
	out := []From{}
	if !inst.Config.Telemetry.Enabled || len(ids) == 0 || (explicit == "" && session == "") {
		return out
	}
	now = now.UTC()
	var mine []byte
	if session != "" {
		mine = readTail(joinPath(inst.Root, session), joinTail)
	}
	if explicit == "" {
		out, _ = joinIn(lines(mine), session, ids, "", "", now)
		return ordered(out, ids)
	}
	out, done := joinIn(lines(mine), session, ids, explicit, how, now)
	for _, day := range []time.Time{now, now.Add(-JoinWindow)} {
		if done {
			break
		}
		raw, err := os.ReadFile(filepath.Join(inst.Root, filepath.FromSlash(Dir), day.Format(dayLayout)+".jsonl")) //nolint:gosec // G304: engine-owned telemetry file
		if err != nil {
			continue
		}
		quoted, _ := json.Marshal(explicit)
		out, done = joinIn(linesWith(raw, []byte(`"qid":`+string(quoted))), "", ids, explicit, how, now)
	}
	if !done && session != "" {
		// A stale STRATA_QID names no search of the last day: use the session.
		return Join(inst, session, ids, "", "", now)
	}
	return ordered(out, ids)
}

func ordered(out []From, ids []string) []From {
	slices.SortStableFunc(out, func(a, b From) int { return slices.Index(ids, a.ID) - slices.Index(ids, b.ID) })
	return out
}

// joinIn reads search lines newest first. With explicit set it wants that
// one search (done: found, nothing else can add anything); otherwise the
// latest search of session inside the window, per id.
func joinIn(searches [][]byte, session string, ids []string, explicit, how string, now time.Time) (found []From, done bool) {
	found = []From{}
	left := slices.Clone(ids)
	for i := len(searches) - 1; i >= 0 && len(left) > 0; i-- {
		var s joinSearch
		if json.Unmarshal(searches[i], &s) != nil || s.QID == "" {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, s.TS)
		switch {
		case explicit != "":
			if s.QID != explicit {
				continue
			}
			for _, id := range left {
				found = append(found, From{ID: id, QID: s.QID, How: how, Rank: s.rank(id)})
			}
			return found, true
		case s.Session == session && !at.Before(now.Add(-JoinWindow)) && !at.After(now):
			left = slices.DeleteFunc(left, func(id string) bool {
				r := s.rank(id)
				if r > 0 {
					found = append(found, From{ID: id, QID: s.QID, How: HowSession, Rank: r})
				}
				return r > 0
			})
		}
	}
	return found, false
}

// linesWith returns the lines of raw that contain needle, in file order.
func linesWith(raw, needle []byte) [][]byte {
	var out [][]byte
	for off := 0; off < len(raw); {
		i := bytes.Index(raw[off:], needle)
		if i < 0 {
			break
		}
		pos := off + i
		start := bytes.LastIndexByte(raw[:pos], '\n') + 1
		end := len(raw)
		if j := bytes.IndexByte(raw[pos:], '\n'); j >= 0 {
			end = pos + j
		}
		out = append(out, raw[start:end])
		off = end + 1
	}
	return out
}
