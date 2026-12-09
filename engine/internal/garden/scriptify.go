package garden

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// bashStat is the usage of one normalized bash command.
type bashStat struct {
	sessions map[string]bool
	days     map[string]bool
	hash     string
	token    string
	lengths  []int
	n        int
}

// scriptify plans the few repeated bash commands worth turning into a script
// (07 §2): the same normalized command at least `[garden.scriptify]`
// min_repeats times across min_sessions sessions on min_days days, whose
// program is not in the skip list (navigation, inspection, script runners;
// `strata` itself is always skipped) and whose typical length is at least
// min_length. Candidates are ranked by sessions × repeats and capped at
// max_tasks; dismissed ones (`strata garden dismiss`) never return.
// Telemetry keeps a hash and the program name, never the command (01 §8), so
// a task cannot show the command: the gardener must recognise it or dismiss it.
func (r *run) scriptify() error {
	cfg := r.inst.Config.Garden.Scriptify
	dismissed, err := Dismissed(r.inst)
	if err != nil {
		return err
	}
	by := map[string]*bashStat{}
	for _, e := range r.tel {
		h, token := e.Str("normalized_hash"), e.Str("first_token")
		if e.Name != "bash" || h == "" || token == "strata" || slices.Contains(cfg.Skip, token) {
			continue
		}
		s := by[h]
		if s == nil {
			s = &bashStat{hash: h, token: token, sessions: map[string]bool{}, days: map[string]bool{}}
			by[h] = s
		}
		s.n++
		s.sessions[e.Session] = true
		s.days[e.Time.UTC().Format(time.DateOnly)] = true
		s.lengths = append(s.lengths, e.Int("length"))
	}
	var tasks []Task
	for _, s := range by {
		id := Scriptify + ":bash:" + s.hash
		if s.n < cfg.MinRepeats || len(s.sessions) < cfg.MinSessions || len(s.days) < cfg.MinDays || median(s.lengths) < cfg.MinLength || dismissed[id] {
			continue
		}
		t := newTask(Scriptify, Low,
			fmt.Sprintf("a `%s …` command ran %d times in %d sessions; telemetry keeps no command text, so if you recognise it write a script (strata new script …), otherwise `strata garden dismiss %s`", s.token, s.n, len(s.sessions), id),
			[]string{"bash:" + s.hash},
			map[string]any{"first_token": s.token, "count": s.n, "sessions": len(s.sessions), "days": len(s.days), "typical_length": median(s.lengths)})
		t.Rank = float64(s.n * len(s.sessions))
		tasks = append(tasks, t)
	}
	slices.SortFunc(tasks, func(a, b Task) int { return cmp.Or(cmp.Compare(b.Rank, a.Rank), cmp.Compare(a.ID, b.ID)) })
	for _, t := range tasks[:min(len(tasks), cfg.MaxTasks)] {
		r.add(t)
	}
	return nil
}

// median returns the middle value of xs (0 for none).
func median(xs []int) int {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	return s[len(s)/2]
}
