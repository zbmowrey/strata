package garden

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// lapseTypes are the lapse-class task types in digest order (D-038).
var lapseTypes = []string{FileInbox, FixOrphan, SplitOversize}

// RenderDigest builds the PR body from the ledger, the run's plan, the
// lapses file and the gardener's optional summary (docs/spec/07 §6).
func RenderDigest(mainRoot string, s *Session) string {
	p, err := LoadProgress(mainRoot, s.Run)
	if err != nil {
		return ""
	}
	plan := loadRunPlan(mainRoot, s.Run)
	var b strings.Builder
	summary := ""
	if raw, err := os.ReadFile(filepath.Join(s.Worktree, filepath.FromSlash(summaryFile))); err == nil { //nolint:gosec // G304: the run's own worktree
		summary = strings.TrimSpace(string(raw))
	}
	// The gardener's summary usually brings its own "## Garden …" heading.
	if !strings.HasPrefix(summary, "## ") {
		fmt.Fprintf(&b, "## Garden %s\n\n", s.Run)
	}
	if summary != "" {
		b.WriteString(summary + "\n\n")
	}
	c := p.Counts()
	fmt.Fprintf(&b, "%d done · %d skipped · %d escalated · attempt %d\n", c[TaskDone], c[TaskSkipped], c[TaskEscalated], s.Attempt)
	retired := func(id string) bool {
		t, ok := plan[id]
		return ok && t.Class == ClassRetirement && t.Type != AgingDraft && t.Type != AgingDeprecated
	}
	for _, sec := range []struct {
		status, title string
		keep          func(id string) bool
	}{
		{TaskEscalated, "Questions raised", nil},
		{TaskDone, "Retired (archived to `_archive/`; reversible)", retired},
		{TaskDone, "Done", func(id string) bool { return !retired(id) }},
		{TaskSkipped, "Skipped / deferred", nil},
	} {
		var lines []string
		for _, id := range p.Order {
			if t := p.Tasks[id]; t.Status == sec.status && (sec.keep == nil || sec.keep(id)) {
				lines = append(lines, digestLine(id, t, plan[id]))
			}
		}
		if len(lines) > 0 {
			fmt.Fprintf(&b, "\n### %s\n%s\n", sec.title, strings.Join(lines, "\n"))
		}
	}
	b.WriteString(lapseSection(mainRoot, s, plan))
	return b.String()
}

func digestLine(id string, t *TaskState, planned Task) string {
	line := "- `" + id + "`"
	if planned.Class == ClassRetirement && planned.Evidence["trust"] == trustUserStated {
		line += " (user-stated)"
	}
	if t.Note != "" {
		line += " — " + t.Note
	}
	return line
}

// loadRunPlan indexes the run's plan by task id (empty when unreadable).
func loadRunPlan(mainRoot, run string) map[string]Task {
	out := map[string]Task{}
	raw, err := os.ReadFile(filepath.Join(RunDir(mainRoot, run), runPlanFile)) //nolint:gosec // G304: engine-owned run state
	if err != nil {
		return out
	}
	var p Plan
	if json.Unmarshal(raw, &p) != nil {
		return out
	}
	for _, t := range p.Tasks {
		if t.Class == "" {
			t.Class = ClassOf(t.Type) // a plan written before classes existed
		}
		out[t.ID] = t
	}
	return out
}

// lapseSection is the digest's "Write-time lapses" section (spec 14 §6):
// the run's lapse-class tasks by type and the sessions whose stop hook gave
// up since the previous finished run. The target is zero; anything else is
// a write-time rule or skill gap to record as an engine finding.
func lapseSection(mainRoot string, s *Session, plan map[string]Task) string {
	counts, legacy, deferred := map[string]int{}, map[string]int{}, map[string]int{}
	for _, t := range plan {
		if t.Class != ClassLapse {
			continue
		}
		counts[t.Type]++
		if t.Evidence["legacy"] == true {
			legacy[t.Type]++
		}
		if d, ok := t.Evidence["deferred"].(string); ok && d != "" {
			deferred[t.Type]++
		}
	}
	abandoned := runLapses(mainRoot, s)
	total := len(abandoned)
	var b strings.Builder
	b.WriteString("\n| Lapse | Count |\n|---|---|\n")
	for _, typ := range lapseTypes {
		total += counts[typ]
		var notes []string
		if n := legacy[typ]; n > 0 {
			notes = append(notes, fmt.Sprintf("%d legacy", n))
		}
		if n := deferred[typ]; n > 0 {
			notes = append(notes, fmt.Sprintf("%d deferred", n))
		}
		cell := strconv.Itoa(counts[typ])
		if len(notes) > 0 {
			cell += " (" + strings.Join(notes, ", ") + ")"
		}
		fmt.Fprintf(&b, "| `%s` | %s |\n", typ, cell)
	}
	fmt.Fprintf(&b, "| abandoned stops | %d |\n", len(abandoned))
	if len(abandoned) > 0 {
		b.WriteString("\nSessions whose stop hook gave up with write-time findings (`" + LapsesFile + "`):\n")
	}
	for _, l := range abandoned {
		fmt.Fprintf(&b, "- %s · session `%s` · %s · %s\n", l.At, l.Session, strings.Join(l.Rules, ", "), strings.Join(l.Paths, ", "))
	}
	head := fmt.Sprintf("\n### Write-time lapses: %d (target 0)\n", total)
	if total > 0 {
		head += "Each is knowledge a session left unfinished. A non-zero count means a write-time rule or skill has a gap: record it as an engine finding.\n"
	}
	return head + b.String()
}

// runLapses returns the lapses this run's plan covered: recorded after the
// previous finished run started and before this run started.
func runLapses(mainRoot string, s *Session) []Lapse {
	hist, err := readHistory(mainRoot)
	if err != nil {
		return nil
	}
	prev := lastFinishedStart(slices.DeleteFunc(slices.Clone(hist), func(e HistoryEntry) bool { return e.Run == s.Run }))
	until, err := time.Parse(time.RFC3339, s.Started)
	if err != nil {
		until = time.Time{}
	}
	out, _ := lapsesSince(mainRoot, prev, until)
	return out
}
