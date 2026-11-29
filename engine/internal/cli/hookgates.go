package cli

import (
	"context"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/gates"
	"github.com/zbmowrey/strata/engine/internal/hooks"
)

func init() { hookGates = runHookGates }

// runHookGates adapts gates.RunStage to the hook contract: edit runs on the
// touched files, stop on the changed files; fix-mode gates apply first.
func runHookGates(ctx context.Context, inst *config.Instance, req hooks.GateRequest) (hooks.GateResult, error) {
	stage, files := req.Stage, req.Paths
	if files == nil {
		var err error
		if files, err = gates.Files(ctx, inst.Root, gates.SelectChanged, nil); err != nil {
			return hooks.GateResult{}, err
		}
	}
	if len(files) == 0 {
		return hooks.GateResult{}, nil
	}
	rep, err := gates.RunStage(ctx, inst, stage, files, gates.StageOptions{Now: time.Now, Fix: true, Scope: req.Scope})
	if err != nil {
		return hooks.GateResult{}, err
	}
	if !rep.Blocked() {
		return hooks.GateResult{}, nil
	}
	rules := map[string]int{}
	blocked := make([]hooks.Blocked, 0, len(rep.Blocking))
	for _, f := range rep.Blocking {
		rules[f.Gate+"/"+f.Rule]++
		blocked = append(blocked, hooks.Blocked{Gate: f.Gate, Rule: f.Rule, File: f.File})
	}
	return hooks.GateResult{Report: gates.Format(rep), Hash: gates.SetHash(rep.Blocking), Rules: rules, Blocked: blocked, Blocking: len(rep.Blocking)}, nil
}
