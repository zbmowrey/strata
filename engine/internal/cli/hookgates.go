package cli

import (
	"context"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/gates"
	"github.com/zbmowrey/strata/engine/internal/hooks"
)

func init() { hookGates = runHookGates }

// stopScanLimit ends a secrets scan that already has a finding to block the
// stop with, and every gate whose timeout blocks. Claude Code kills the Stop hook after 120 s, and a killed hook
// reports nothing.
var stopScanLimit = 100 * time.Second // a variable for tests

// runHookGates adapts gates.RunStage to the hook contract: edit runs on the
// touched files, stop on the changed files; fix-mode gates apply first.
func runHookGates(ctx context.Context, inst *config.Instance, req hooks.GateRequest) (hooks.GateResult, error) {
	stage, files := req.Stage, req.Paths
	opt := gates.StageOptions{Now: time.Now, Fix: true, Scope: req.Scope, NotYours: req.NotYours}
	if stage == gates.StageStop {
		opt.HookLimit = time.Now().Add(stopScanLimit)
		if req.CanBlock {
			opt.Deadline = opt.HookLimit
		}
	}
	if files == nil {
		var err error
		if files, err = gates.Files(ctx, inst.Root, gates.SelectChanged, nil); err != nil {
			return hooks.GateResult{}, err
		}
	}
	if len(files) == 0 {
		return hooks.GateResult{}, nil
	}
	rep, err := gates.RunStage(ctx, inst, stage, files, opt)
	if err != nil {
		return hooks.GateResult{}, err
	}
	notYours := splitNotYours(rep, req.NotYours)
	if !rep.Blocked() {
		return hooks.GateResult{NotYours: notYours}, nil
	}
	rules := map[string]int{}
	blocked := make([]hooks.Blocked, 0, len(rep.Blocking))
	for _, f := range rep.Blocking {
		rules[f.Gate+"/"+f.Rule]++
		blocked = append(blocked, hooks.Blocked{Gate: f.Gate, Rule: f.Rule, File: f.File})
	}
	return hooks.GateResult{Report: gates.Format(rep), ScanNotes: rep.ScanNotes(), Hash: gates.SetHash(rep.Blocking), Rules: rules, Blocked: blocked, Blocking: len(rep.Blocking), NotYours: notYours}, nil
}

// splitNotYours moves blocking findings in files another session changed
// last (notYours: file → session) to the advisory list and returns them
// (docs/spec/06-gates.md §2.3). A finding with no file, or in a file nobody
// else holds a current claim on, keeps blocking.
func splitNotYours(rep *gates.Report, notYours map[string]string) []hooks.Blocked {
	if len(notYours) == 0 {
		return nil
	}
	var moved []hooks.Blocked
	own := rep.Blocking[:0:0]
	for _, f := range rep.Blocking {
		sess, ok := notYours[f.File]
		if !ok || f.File == "" {
			own = append(own, f)
			continue
		}
		moved = append(moved, hooks.Blocked{Gate: f.Gate, Rule: f.Rule, File: f.File, Session: sess})
		rep.Advisory = append(rep.Advisory, f)
	}
	rep.Blocking = own
	return moved
}
