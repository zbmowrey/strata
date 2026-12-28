package hooks

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/garden"
	"github.com/zbmowrey/strata/engine/internal/knowledge"
	"github.com/zbmowrey/strata/engine/internal/lint"
	"github.com/zbmowrey/strata/engine/internal/render"
)

// NudgeText is the once-per-session knowledge checkpoint (docs/spec/08 §4.5).
const NudgeText = "Knowledge checkpoint: capture anything non-obvious you learned and file it (strata capture …, then strata file …), and update the project handoff if this is multi-session work — or reply that there is nothing to capture."

// stop regenerates the hubs for the session's own work, runs stop-stage
// gates with the loop guard, then the knowledge nudge.
func (h *handler) stop() (outcome, error) {
	own, known := OwnWork(h.inst.Root, h.in.SessionID)
	scope := lint.Scope{Session: h.in.SessionID, Own: own, OwnKnown: known}
	note := h.refreshHubs(own)
	var gr GateResult
	if h.env.Gates != nil {
		var err error
		s := LoadState(h.inst.Root, h.in.SessionID)
		req := GateRequest{
			Stage: lint.StageStop, Scope: scope, NotYours: NotYours(h.inst.Root, h.in.SessionID),
			CanBlock: s.LastFindings == "" || s.StopBlocks < h.inst.Config.Gates.StopMaxBlocks,
		}
		if gr, err = h.env.Gates(h.ctx, h.inst, req); err != nil {
			return outcome{}, err
		}
	}
	var out outcome
	err := update(h.inst.Root, h.in.SessionID, func(s *State) { out = h.decideStop(s, gr) })
	if err != nil {
		return outcome{}, err
	}
	out.stderr = note + out.stderr
	if out.label == "abandoned" {
		_ = h.tel.Emit("gate", map[string]any{"stage": stop, "result": "abandoned", "blocking": gr.Blocking, "rules": ruleList(gr.Rules)})
		out.stderr += h.recordLapse(gr)
	}
	return out, nil
}

// recordLapse appends the write-time findings an abandoned stop leaves
// behind to .strata/garden/lapses.jsonl (docs/spec/14 §2): garden debt and
// a digest line. Other gates' findings (tests, lint of code) are not
// knowledge lapses and are not recorded. A write failure is reported only.
func (h *handler) recordLapse(gr GateResult) string {
	l := garden.Lapse{At: h.env.Now().UTC().Format(time.RFC3339), Session: h.in.SessionID}
	for _, b := range gr.Blocked {
		if lint.IsWriteTime(b.Rule) {
			l.Rules = append(l.Rules, b.Gate+"/"+b.Rule)
			l.Paths = append(l.Paths, b.File)
		}
	}
	if len(l.Rules) == 0 {
		return ""
	}
	if err := garden.AppendLapse(h.inst.Root, l); err != nil {
		return fmt.Sprintf("strata hook stop: lapse not recorded: %v\n", err)
	}
	return "write-time lapse recorded for the gardener (" + garden.LapsesFile + ")\n"
}

// refreshHubs regenerates the hubs when the session's own work includes
// shards (docs/spec/14 §5), so hubs/stale normally fires only for hand
// edits at commit. A failure is reported and does not stop the gates.
func (h *handler) refreshHubs(own []string) string {
	if len(own) == 0 {
		return ""
	}
	if _, err := knowledge.New(h.inst, h.env.Now, h.tel).RefreshHubs(h.ctx, own); err != nil {
		return fmt.Sprintf("strata hook stop: hubs not regenerated: %v\n", err)
	}
	return ""
}

// decideStop applies the loop guard (docs/spec/06 §2.1) and the nudge.
// Findings in other sessions' files never block; they ride along as an
// advisory (docs/spec/06 §2.3).
func (h *handler) decideStop(s *State, gr GateResult) outcome {
	out := h.decideOwn(s, gr)
	adv := notYoursReport(gr.NotYours)
	if adv == "" {
		return out
	}
	var b struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	_ = json.Unmarshal([]byte(out.stdout), &b)
	switch {
	case b.Decision == "block": // own findings or the nudge: the advisory follows
		out.stdout = blockJSON(strings.TrimRight(b.Reason, "\n") + "\n\n" + adv)
	case out.stdout == "": // clean: shown to the user, the stop goes ahead
		out.stdout = systemMessage(adv)
		out.stderr += adv
	default: // abandoned: its message stands; the advisory goes to stderr
		out.stderr += adv
	}
	return out
}

// maxNotYoursLines bounds the not-yours advisory.
const maxNotYoursLines = 8

// notYoursReport renders the not-yours findings, "" when there are none.
func notYoursReport(bs []Blocked) string {
	if len(bs) == 0 {
		return ""
	}
	sessions := map[string]bool{}
	for _, b := range bs {
		sessions[b.Session] = true
	}
	lines := []string{fmt.Sprintf("strata gates ⚠ %s in files changed by %s (not yours: advisory here, blocking for the session that changed them)",
		render.Plural(len(bs), "finding"), render.Plural(len(sessions), "other session"))}
	var files []string
	rules := map[string][]string{}
	owner := map[string]string{}
	for _, b := range bs {
		rule := b.Gate + "/" + b.Rule
		if b.Rule == "" {
			rule = b.Gate
		}
		if _, ok := rules[b.File]; !ok {
			files = append(files, b.File)
			owner[b.File] = b.Session
		}
		if !slices.Contains(rules[b.File], rule) {
			rules[b.File] = append(rules[b.File], rule)
		}
	}
	for i, f := range files {
		if i == maxNotYoursLines {
			lines = append(lines, fmt.Sprintf("  … and %s (strata check --changed)", render.Plural(len(files)-i, "more file")))
			break
		}
		lines = append(lines, fmt.Sprintf("  %s  %s  (session %s)", f, strings.Join(rules[f], ", "), shortID(owner[f])))
	}
	return strings.Join(lines, "\n") + "\n"
}

// shortID is the first 8 characters of a session id.
func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// decideOwn applies the loop guard and the nudge to this session's findings.
func (h *handler) decideOwn(s *State, gr GateResult) outcome {
	s.LastBlocking = gr.Blocking
	if gr.Blocking > 0 {
		s.GateFailures++
		switch {
		case gr.Hash != s.LastFindings:
			// New or changed finding set: progress resets the counter.
			s.LastFindings, s.StopBlocks = gr.Hash, 1
		case s.StopBlocks < h.inst.Config.Gates.StopMaxBlocks:
			s.StopBlocks++
		default:
			msg := fmt.Sprintf("✗ %s unresolved — see strata check", render.Plural(gr.Blocking, "blocking finding"))
			msg = strings.Join(append([]string{msg}, gr.ScanNotes...), "\n")
			return outcome{stdout: systemMessage(msg), stderr: msg + "\n", label: "abandoned"}
		}
		return outcome{stdout: blockJSON(gr.Report), label: labelBlocked}
	}
	s.LastFindings, s.StopBlocks = "", 0
	if h.wantNudge(s) {
		s.Nudged = true
		return outcome{stdout: blockJSON(NudgeText), label: "nudged"}
	}
	return outcome{label: "clean"}
}

func (h *handler) wantNudge(s *State) bool {
	if h.inst.Config.Hooks.StopNudge != "once" || h.env.Subagent || s.Nudged || s.Captured {
		return false
	}
	return s.CodeChanged || s.GateFailures > 0 || s.Corrections
}

// ruleList renders rule counts as the gate event's [{id,count}] list.
func ruleList(m map[string]int) []map[string]any {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		out = append(out, map[string]any{"id": id, "count": m[id]})
	}
	return out
}
