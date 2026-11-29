package hooks

import (
	"fmt"
	"slices"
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
		if gr, err = h.env.Gates(h.ctx, h.inst, GateRequest{Stage: lint.StageStop, Scope: scope}); err != nil {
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
		_ = h.tel.Emit("gate", map[string]any{"stage": "stop", "result": "abandoned", "blocking": gr.Blocking, "rules": ruleList(gr.Rules)})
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
func (h *handler) decideStop(s *State, gr GateResult) outcome {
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
			return outcome{stdout: systemMessage(msg), stderr: msg + "\n", label: "abandoned"}
		}
		return outcome{stdout: blockJSON(gr.Report), label: "blocked"}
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
