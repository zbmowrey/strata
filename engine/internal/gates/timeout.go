package gates

import (
	"errors"
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/finding"
)

// A gate with timeout_blocks set does not pass when it ran out of time: a
// check that did not finish says nothing about what it did not reach.

func (g *Gate) validateTimeoutBlocks() []error {
	if g.TimeoutBlocks && (!g.IsBlocking() || g.Builtin != "") {
		return []error{errors.New("timeout_blocks needs a blocking gate with a cmd")}
	}
	return nil
}

// timeoutMessage says how a run ended; early is an end by Request.Deadline.
func (g *Gate) timeoutMessage(early bool) string {
	switch {
	case !early:
		return "gate timed out after " + g.Timeout
	case g.TimeoutBlocks:
		return "gate stopped early, before the Stop hook itself runs out of time"
	}
	return "scan stopped early, so that the findings already known are reported in time"
}

// splitTimeouts takes the timeouts that block out of fs. A baseline must not
// absorb them.
func (g *Gate) splitTimeouts(fs []finding.Finding) (rest, timeouts []finding.Finding) {
	if !g.TimeoutBlocks {
		return fs, nil
	}
	rest = fs[:0:0]
	for _, f := range fs {
		if f.Rule == ruleTimeout {
			timeouts = append(timeouts, f)
		} else {
			rest = append(rest, f)
		}
	}
	return rest, timeouts
}

// explainTimeouts keeps one of each timeout that blocks and says in it what
// happened and how to go on.
func (g *Gate) explainTimeouts(req Request, fs []finding.Finding) []finding.Finding {
	fs, timeouts := g.splitTimeouts(fs)
	for _, f := range addNew(nil, timeouts) {
		f.Severity = finding.Error
		f.Message += ", so the check did not finish and what it did not reach is unchecked; this gate blocks on a timeout (timeout_blocks)"
		f.FixHint = g.timeoutHint(req)
		fs = append(fs, f)
	}
	return fs
}

// timeoutHint says how to repeat the check and how to run its tool by hand,
// without a time limit.
func (g *Gate) timeoutHint(req Request) string {
	again := "strata check "
	switch req.Stage {
	case StageCommit:
		again += "--staged"
	case StageCI:
		again += "--all"
	case StageStop:
		again += "--changed"
	default:
		again += "--changed --stage " + req.Stage
	}
	argv := slices.Clone(g.command(req))
	if g.Scope == ScopeRepo {
		argv = Argv(argv, g.Targets(nil))
	}
	hint := "try again when the machine is less busy: `" + again + " --gate " + g.ID + "`. By hand, with no time limit: `" + strings.Join(argv, " ") + "`"
	if g.Workdir != "" {
		hint += " in " + g.Workdir
	}
	return hint + " (this shows what the tool finds; only a check that finishes lifts the block)"
}
