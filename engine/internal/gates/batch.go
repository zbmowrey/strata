package gates

import (
	"context"
	"slices"

	"github.com/zbmowrey/strata/engine/internal/finding"
)

// maxTargetBytes bounds the {targets} of one tool run. The kernel refuses an
// exec whose arguments and environment pass ARG_MAX (1 MiB on macOS), so a
// longer list never starts the tool. The margin covers any environment and a
// tool that hands the list on to another command.
const maxTargetBytes = 128 << 10

// batches splits targets, in order, into runs of at most limit bytes each,
// counting every argument's terminator and pointer. A target longer than the
// limit still gets a batch of its own: nothing is ever dropped.
func batches(targets []string, limit int) [][]string {
	var out [][]string
	start, size := 0, 0
	for i, t := range targets {
		n := len(t) + 9
		if i > start && size+n > limit {
			out = append(out, targets[start:i])
			start, size = i, 0
		}
		size += n
	}
	return append(out, targets[start:])
}

// runBatched runs a file-scope gate as many times as its target list needs
// and merges the results, keeping the worst status. Each run gets the gate's
// whole timeout. Other gates run once, with argv as given.
func (r *Runner) runBatched(ctx context.Context, g *Gate, cmd, files, argv []string) (string, []finding.Finding) {
	if g.Scope != ScopeFile || !slices.Contains(cmd, "{targets}") {
		return r.runTool(ctx, g, argv)
	}
	status := StatusSkipped
	var all []finding.Finding
	for _, b := range batches(g.Targets(files), maxTargetBytes) {
		st, fs := r.runTool(ctx, g, Argv(cmd, b))
		status = worseStatus(status, st)
		all = append(all, fs...)
		if st == StatusMissing {
			break
		}
	}
	return status, all
}
