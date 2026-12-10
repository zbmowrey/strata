package search

import (
	"context"
	"fmt"
	"strings"
)

// Departures (docs/spec/02-knowledge.md §2.4): a live shard's departs_from
// names the general documents it breaks on purpose. Search and show read the
// inverse from the index and show it with the general document. Nothing
// here changes a score or the order.

// Departure is one live shard that breaks the shown document on purpose.
type Departure struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
	What   string `json:"what"`
}

// departuresSQL lists the incoming departures of a set of ids from live
// public shards, ordered by target and then source id.
const departuresSQL = `SELECT x.dst_id, d.id, x.reason, x.what FROM departures x JOIN docs d ON d.rowid = x.src
	WHERE d.private = 0 AND coalesce(d.status, '') NOT IN ('archived', 'superseded', 'deprecated') AND x.dst_id IN (%s)
	ORDER BY x.dst_id, d.id`

// departuresTo returns the incoming departures of each id.
func (s *Searcher) departuresTo(ctx context.Context, ids []string) (map[string][]Departure, error) {
	if len(ids) == 0 {
		return map[string][]Departure{}, nil
	}
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db().QueryContext(ctx, fmt.Sprintf(departuresSQL, placeholders(len(args))), args...)
	if err != nil {
		return nil, fmt.Errorf("departures: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]Departure{}
	for rows.Next() {
		var dst string
		var d Departure
		if err := rows.Scan(&dst, &d.ID, &d.Reason, &d.What); err != nil {
			return nil, fmt.Errorf("departures: %w", err)
		}
		out[dst] = append(out[dst], d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("departures: %w", err)
	}
	return out, nil
}

// DeparturesHeading opens the derived section full show appends.
const DeparturesHeading = "## Departures (derived: shards that break this on purpose)"

// departuresListed is how many source ids the compact line names.
const departuresListed = 3

// DeparturesSection is the derived section a full show of the whole
// document appends after the body ("" otherwise, or with no departures).
func (d *ShownDoc) DeparturesSection() string {
	if len(d.Departures) == 0 || d.mode != ShowFull || d.Section != "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(DeparturesHeading + "\n")
	for _, dep := range d.Departures {
		fmt.Fprintf(&b, "- %s (%s): %s\n", dep.ID, dep.Reason, dep.What)
	}
	return b.String()
}

// DeparturesLine is the one compact line the meta and brief modes show:
// `departures: 2 (a, b)` ("" otherwise, or with no departures).
func (d *ShownDoc) DeparturesLine() string {
	if len(d.Departures) == 0 || (d.mode != ShowMeta && d.mode != ShowBrief) {
		return ""
	}
	ids := make([]string, 0, len(d.Departures))
	for _, dep := range d.Departures {
		ids = append(ids, dep.ID)
	}
	return fmt.Sprintf("departures: %d (%s)\n", len(ids), ListIDs(ids, departuresListed))
}

// ListIDs joins at most n ids with ", " and counts the rest as " +N".
func ListIDs(ids []string, n int) string {
	if len(ids) <= n {
		return strings.Join(ids, ", ")
	}
	return strings.Join(ids[:n], ", ") + fmt.Sprintf(" +%d", len(ids)-n)
}

// markDepartures lists on each hit the ids of the shards that depart from
// it. Best effort, like markDrift: a failed lookup leaves hits unmarked.
func (s *Searcher) markDepartures(ctx context.Context, hits []Hit) {
	ids := make([]string, 0, len(hits))
	for _, h := range hits {
		ids = append(ids, h.ID)
	}
	deps, err := s.departuresTo(ctx, ids)
	if err != nil {
		return
	}
	for i := range hits {
		for _, d := range deps[hits[i].ID] {
			hits[i].Departures = append(hits[i].Departures, d.ID)
		}
	}
}
