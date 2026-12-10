package telemetry

import (
	"bytes"
	"encoding/json"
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

// Join resolves each shown id to a search, so the caller passes nothing:
// the search named by explicit (how says where it came from) when one is
// given, otherwise the latest search of the same session within JoinWindow
// that listed the id. Ids no search listed are left out. With an empty
// session only an explicit id is used: unrelated commands share "". Only
// daily files are read (searches older engines logged carry no id).
func Join(inst *config.Instance, session string, ids []string, explicit, how string, now time.Time) []From {
	out := []From{}
	if !inst.Config.Telemetry.Enabled || len(ids) == 0 || (explicit == "" && session == "") {
		return out
	}
	now = now.UTC()
	left := slices.Clone(ids)
	for _, day := range []time.Time{now, now.Add(-JoinWindow)} {
		path := filepath.Join(inst.Root, filepath.FromSlash(Dir), day.Format(dayLayout)+".jsonl")
		raw, err := os.ReadFile(path) //nolint:gosec // G304: engine-owned telemetry file
		if err != nil {
			continue
		}
		found, done := joinIn(raw, session, left, explicit, how, now.Add(-JoinWindow))
		out = append(out, found...)
		left = slices.DeleteFunc(left, func(id string) bool {
			return slices.ContainsFunc(found, func(f From) bool { return f.ID == id })
		})
		if done || len(left) == 0 {
			break
		}
	}
	if explicit != "" && len(out) == 0 && session != "" {
		// A stale STRATA_QID names no search of the last day: use the session.
		return Join(inst, session, ids, "", "", now)
	}
	slices.SortStableFunc(out, func(a, b From) int { return slices.Index(ids, a.ID) - slices.Index(ids, b.ID) })
	return out
}

// joinIn walks one day's lines newest first. done reports that the explicit
// search was found, so no older file can add anything.
func joinIn(raw []byte, session string, ids []string, explicit, how string, oldest time.Time) (found []From, done bool) {
	needle, _ := json.Marshal(session)
	if explicit != "" {
		needle, _ = json.Marshal(explicit)
	}
	left := slices.Clone(ids)
	for end := len(raw); end > 0 && len(left) > 0; {
		start := bytes.LastIndexByte(raw[:max(end-1, 0)], '\n') + 1
		s, ok := parseJoinSearch(raw[start:end], needle)
		end = start
		switch {
		case !ok:
		case explicit != "":
			if s.QID != explicit {
				continue
			}
			for _, id := range left {
				found = append(found, From{ID: id, QID: s.QID, How: how, Rank: s.rank(id)})
			}
			return found, true
		case s.Session == session && !s.at().Before(oldest):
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

var searchMark = []byte(`"event":"search"`)

// parseJoinSearch decodes a line when it is a search event with a query id
// that mentions needle (cheap byte checks first: most lines are neither).
func parseJoinSearch(line, needle []byte) (joinSearch, bool) {
	var s joinSearch
	if !bytes.Contains(line, searchMark) || !bytes.Contains(line, needle) {
		return s, false
	}
	if json.Unmarshal(line, &s) != nil || s.QID == "" {
		return s, false
	}
	return s, true
}

// at is the search's time (zero when unreadable, which is before any window).
func (s joinSearch) at() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s.TS)
	return t
}
