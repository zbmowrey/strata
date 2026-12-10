package garden

import (
	"slices"
	"time"

	"github.com/zbmowrey/strata/engine/internal/telemetry"
)

// FlagWindow is how long a reader's flag stays open, in days. Telemetry
// retention keeps flag events that long even when [telemetry] retention is
// shorter (telemetry.FlagDays).
const FlagWindow = telemetry.FlagDays

// flagReasons is how many of the latest reasons a task carries.
const flagReasons = 3

// flags: documents readers reported with `strata flag` (unclear, contradicts,
// stale) and nobody has resolved since. A "resolved" flag closes the earlier
// ones on that document; a document that is gone or archived needs no review.
// Know L-025: blind readers flagged 93% of planted defects they met and no
// clean document, so a flag is worth a look.
func (r *run) flags() error {
	type agg struct {
		kinds    map[string]int
		sessions map[string]bool
		last     time.Time
		reasons  []string
		n        int
	}
	cutoff := r.today.AddDate(0, 0, -FlagWindow)
	by := map[string]*agg{}
	for _, e := range r.tel { // oldest first
		id, kind := e.Str("id"), e.Str("kind")
		if e.Name != "flag" || id == "" || e.Time.Before(cutoff) {
			continue
		}
		if kind == "resolved" {
			delete(by, id)
			continue
		}
		g := by[id]
		if g == nil {
			g = &agg{kinds: map[string]int{}, sessions: map[string]bool{}}
			by[id] = g
		}
		g.n++
		g.kinds[kind]++
		g.sessions[e.Session] = true
		g.last = e.Time
		if why := e.Str("why"); why != "" {
			g.reasons = append(g.reasons, kind+": "+why)
		}
	}
	ids := make([]string, 0, len(by))
	for id := range by {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		rec := r.data.byID[id]
		if rec == nil || rec.Status == "archived" {
			continue
		}
		g := by[id]
		reasons := g.reasons
		if len(reasons) > flagReasons {
			reasons = reasons[len(reasons)-flagReasons:]
		}
		t := newTask(ReviewFlag, Low,
			"re-read it against its sources and fix what the readers reported, or decide it stands; then run `strata flag <id> resolved \"<what you did>\"`",
			[]string{id},
			map[string]any{evPath: rec.Src, "flags": g.n, "sessions": len(g.sessions), "kinds": g.kinds, "reasons": reasons, "last": g.last.UTC().Format(time.DateOnly)})
		t.Rank = float64(g.n)
		r.add(t)
	}
	return nil
}
