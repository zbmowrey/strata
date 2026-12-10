package telemetry

import (
	"slices"
	"strings"
	"time"
)

// TrailOpen is one shown id in a session trail.
type TrailOpen struct {
	At   time.Time `json:"at"`
	ID   string    `json:"id"`
	How  string    `json:"how,omitempty"` // flag, env, session, or inferred (joined now, from old events)
	Rank int       `json:"rank,omitempty"`
}

// TrailSearch is one search of a session with the shows joined to it.
type TrailSearch struct {
	At       time.Time   `json:"at"`
	QID      string      `json:"qid,omitempty"`
	Query    string      `json:"query,omitempty"`
	TopIDs   []string    `json:"top_ids"`
	Opened   []TrailOpen `json:"opened"`
	NResults int         `json:"n_results"`
	MS       int         `json:"ms"`
	Zero     bool        `json:"zero"`
}

// Trail is one session's searches in time order, each with the shows joined
// to it, and the shows no search of the session listed.
type Trail struct {
	Session  string        `json:"session"`
	Searches []TrailSearch `json:"searches"`
	Unjoined []TrailOpen   `json:"unjoined"`
}

// SessionsMatching returns the session ids in recs that start with prefix.
func SessionsMatching(recs []Record, prefix string) []string {
	var out []string
	for _, r := range recs {
		if r.Session != "" && strings.HasPrefix(r.Session, prefix) && !slices.Contains(out, r.Session) {
			out = append(out, r.Session)
		}
	}
	return out
}

// BuildTrail joins the search and show events of one session. A show the
// engine joined when it ran is placed by its recorded query id; a show from
// an older engine (no join on the event) is placed now, on the latest earlier
// search whose top ids list it, and marked inferred.
func BuildTrail(recs []Record, session string) Trail {
	tr := Trail{Session: session, Searches: []TrailSearch{}, Unjoined: []TrailOpen{}}
	byQID := map[string]int{}
	for _, r := range recs {
		if r.Session != session {
			continue
		}
		switch r.Name {
		case "search":
			s := TrailSearch{
				At: r.Time, QID: r.Str("qid"), Query: r.Str("query"), NResults: r.Int("n_results"), MS: r.Int("ms"),
				TopIDs: append(r.Strs("top_ids"), r.Strs("more_ids")...), Opened: []TrailOpen{},
			}
			s.Zero, _ = r.Fields["zero"].(bool)
			if s.QID != "" {
				byQID[s.QID] = len(tr.Searches)
			}
			tr.Searches = append(tr.Searches, s)
		case "show":
			tr.place(r, byQID)
		}
	}
	return tr
}

func (tr *Trail) place(r Record, byQID map[string]int) {
	joined := map[string]From{}
	for _, f := range FromOf(r) {
		joined[f.ID] = f
	}
	for _, id := range r.Strs("ids") {
		open := TrailOpen{At: r.Time, ID: id}
		if f, ok := joined[id]; ok {
			if i, ok := byQID[f.QID]; ok {
				open.Rank, open.How = f.Rank, f.How
				tr.Searches[i].Opened = append(tr.Searches[i].Opened, open)
				continue
			}
		} else if i, rank := tr.infer(id); rank > 0 {
			open.Rank, open.How = rank, "inferred"
			tr.Searches[i].Opened = append(tr.Searches[i].Opened, open)
			continue
		}
		tr.Unjoined = append(tr.Unjoined, open)
	}
}

// infer finds the latest search so far that lists id.
func (tr *Trail) infer(id string) (index, rank int) {
	base := baseID(id)
	for i := len(tr.Searches) - 1; i >= 0; i-- {
		for j, t := range tr.Searches[i].TopIDs {
			if t == id || t == base {
				return i, j + 1
			}
		}
	}
	return 0, 0
}
