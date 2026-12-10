package telemetry

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
)

// RollupDir holds the monthly aggregates of expired days, relative to the
// instance root. It is a directory of its own so that nothing globbing
// telemetry/*.jsonl reads an aggregate as events.
const RollupDir = Dir + "/rollup"

// DayCounts is what stays of one expired day: counts and document ids, never
// query text, filters, session ids or any other free text.
type DayCounts struct {
	Events      map[string]int `json:"events"`             // per event name
	Shown       map[string]int `json:"shown,omitempty"`    // document id: times shown
	Surfaced    map[string]int `json:"surfaced,omitempty"` // document id: times in a search's top ids
	Ran         map[string]int `json:"ran,omitempty"`      // script id: runs
	Total       int            `json:"total"`
	Sessions    int            `json:"sessions"`
	Searches    int            `json:"searches"`
	ZeroResults int            `json:"zero_results"`
	Shows       int            `json:"shows"`        // shown ids
	ShowsJoined int            `json:"shows_joined"` // shown ids the engine joined to a search
}

// Rollup is one month's aggregate file (rollup/YYYY-MM.json).
type Rollup struct {
	Days  map[string]*DayCounts `json:"days"` // YYYY-MM-DD
	Month string                `json:"month"`
	V     int                   `json:"v"`
}

// roller accumulates the expired lines of one prune run by day.
type roller struct {
	byDay    map[string]*DayCounts
	sessions map[string]map[string]bool
}

func newRoller() *roller {
	return &roller{byDay: map[string]*DayCounts{}, sessions: map[string]map[string]bool{}}
}

type rollLine struct {
	Event   string   `json:"event"`
	ID      string   `json:"id"`
	Session string   `json:"session"`
	TopIDs  []string `json:"top_ids"`
	IDs     []string `json:"ids"`
	From    []From   `json:"from"`
	Zero    bool     `json:"zero"`
}

// add counts one raw line under day. A line that is not JSON counts as an
// event named "malformed".
func (r *roller) add(day time.Time, line []byte) {
	key := day.Format(dayLayout)
	d := r.byDay[key]
	if d == nil {
		d = &DayCounts{Events: map[string]int{}, Shown: map[string]int{}, Surfaced: map[string]int{}, Ran: map[string]int{}}
		r.byDay[key] = d
		r.sessions[key] = map[string]bool{}
	}
	var e rollLine
	if json.Unmarshal(line, &e) != nil || e.Event == "" {
		e = rollLine{Event: "malformed"}
	}
	d.Total++
	d.Events[e.Event]++
	if e.Session != "" {
		r.sessions[key][e.Session] = true
		d.Sessions = len(r.sessions[key])
	}
	switch e.Event {
	case "search":
		d.Searches++
		if e.Zero {
			d.ZeroResults++
		}
		for _, id := range e.TopIDs {
			d.Surfaced[id]++
		}
	case "show":
		d.Shows += len(e.IDs)
		d.ShowsJoined += len(e.From)
		for _, id := range e.IDs {
			d.Shown[baseID(id)]++
		}
	case "script_run":
		if e.ID != "" {
			d.Ran[e.ID]++
		}
	}
}

func (r *roller) days() []string {
	out := make([]string, 0, len(r.byDay))
	for d := range r.byDay {
		out = append(out, d)
	}
	slices.Sort(out)
	return out
}

// merge puts the run's days into their monthly aggregates and returns the
// months to write and the days it took. A day's entry replaces the stored one
// unless the stored one counted more events: that is a repeat after a crash
// that had already deleted some of the day's files, or the late removal of a
// flag from a day counted before. Such a day is left as it is and not listed.
func (r *roller) merge(root string) (map[string]*Rollup, []string, error) {
	months := map[string]*Rollup{}
	taken := []string{}
	for _, day := range r.days() {
		month := day[:len(monthLayout)]
		ro := months[month]
		if ro == nil {
			var err error
			if ro, err = readRollup(root, month); err != nil {
				return nil, nil, err
			}
			months[month] = ro
		}
		if old := ro.Days[day]; old == nil || old.Total <= r.byDay[day].Total {
			ro.Days[day] = r.byDay[day]
			taken = append(taken, day)
		}
	}
	return months, taken, nil
}

// writeRollups writes the monthly aggregates merge returned.
func writeRollups(root string, months map[string]*Rollup) error {
	for month, ro := range months {
		raw, err := json.MarshalIndent(ro, "", " ")
		if err != nil {
			return fmt.Errorf("telemetry: %w", err)
		}
		path := filepath.Join(root, filepath.FromSlash(RollupDir), month+".json")
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return fmt.Errorf("telemetry: %w", err)
		}
		if err := fsutil.WriteAtomic(path, append(raw, '\n'), 0o600); err != nil {
			return fmt.Errorf("telemetry: %w", err)
		}
	}
	return nil
}

func readRollup(root, month string) (*Rollup, error) {
	ro := &Rollup{V: 1, Month: month, Days: map[string]*DayCounts{}}
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(RollupDir), month+".json")) //nolint:gosec // G304: engine-owned telemetry file
	if errors.Is(err, os.ErrNotExist) {
		return ro, nil
	}
	if err != nil {
		return nil, fmt.Errorf("telemetry: %w", err)
	}
	if err := json.Unmarshal(raw, ro); err != nil {
		return nil, fmt.Errorf("telemetry rollup %s: %w", month, err)
	}
	if ro.Days == nil {
		ro.Days = map[string]*DayCounts{}
	}
	return ro, nil
}

// RolledDay is one aggregated day with its date.
type RolledDay struct {
	*DayCounts
	Day time.Time
}

// Rolled returns the aggregated days at or after since (zero = all), oldest
// first: what is left of the days retention removed.
func Rolled(inst *config.Instance, since time.Time) ([]RolledDay, error) {
	paths, err := filepath.Glob(filepath.Join(inst.Root, filepath.FromSlash(RollupDir), "*.json"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: %w", err)
	}
	var out []RolledDay
	for _, p := range paths {
		ro, err := readRollup(inst.Root, strings.TrimSuffix(filepath.Base(p), ".json"))
		if err != nil {
			return nil, err
		}
		for day, c := range ro.Days {
			t, err := time.Parse(dayLayout, day)
			if err != nil || c == nil || t.AddDate(0, 0, 1).Before(since) {
				continue
			}
			out = append(out, RolledDay{Day: t, DayCounts: c})
		}
	}
	slices.SortFunc(out, func(a, b RolledDay) int { return a.Day.Compare(b.Day) })
	return out, nil
}

// baseID strips a "#section" from a shown id.
func baseID(id string) string {
	base, _, _ := strings.Cut(id, "#")
	return base
}
