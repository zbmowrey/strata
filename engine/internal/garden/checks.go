package garden

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
)

// checkOutputTail is how much of a failing check's combined output its task keeps.
const checkOutputTail = 4 << 10

// Check statuses in the plan's checks list.
const (
	CheckPass    = "pass"
	CheckFail    = "fail"
	CheckTimeout = "timeout"
	CheckNotRun  = "not-run" // the read-only analysis lists checks without running them
)

// CheckResult is one instance check's outcome.
type CheckResult struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Duration string `json:"duration,omitempty"`
}

// instanceChecks runs the instance's [[garden.checks]] (07 §2) when the plan
// is written (--plan, garden start). The read-only analysis only lists them;
// --auto never gets here. A non-zero exit or a timeout plans an
// instance-check task whose risk is the check's priority.
func (r *run) instanceChecks() error {
	for _, c := range r.inst.Config.Garden.Checks {
		if !r.opt.Apply {
			r.plan.Checks = append(r.plan.Checks, CheckResult{Name: c.Name, Status: CheckNotRun})
			continue
		}
		res, ev := runCheck(r.ctx, r.inst.Root, c)
		if err := r.ctx.Err(); err != nil {
			return err //nolint:wrapcheck // the caller's own cancellation
		}
		r.plan.Checks = append(r.plan.Checks, res)
		if res.Status == CheckPass {
			continue
		}
		action := c.Note
		if action == "" {
			action = "find why the check fails in the instance, fix it and re-run its command"
		}
		r.add(newTask(InstanceCheck, c.Priority, action, []string{"check:" + c.Name}, ev))
	}
	return nil
}

// runCheck runs one check with `sh -c` in root, in its own process group so
// a timeout stops everything it started.
func runCheck(ctx context.Context, root string, c config.Check) (CheckResult, map[string]any) {
	cctx, cancel := context.WithTimeout(ctx, c.Timeout.D())
	defer cancel()
	// nosemgrep: semgrep.no-shell-interpolation -- an instance check is a shell command by design (D-042); it comes from the instance's own config, the trust of gates.toml, and nothing is interpolated into it
	cmd := exec.CommandContext(cctx, "sh", "-c", c.Run) //nolint:gosec // G204: the command comes from the instance's own config, the same trust as gates.toml
	cmd.Dir = root
	cmd.Env = append(os.Environ(), Env+"=1", "STRATA_NO_AUTOLAUNCH=1")
	out := &tailBuffer{max: checkOutputTail}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = groupAttr()
	cmd.Cancel = func() error { killGroup(cmd); return nil }
	cmd.WaitDelay = 2 * time.Second
	start := time.Now()
	err := cmd.Run()
	res := CheckResult{Name: c.Name, Status: CheckPass, Duration: time.Since(start).Round(time.Millisecond).String()}
	var exit any
	var ee *exec.ExitError
	switch {
	case errors.Is(cctx.Err(), context.DeadlineExceeded):
		res.Status, exit = CheckTimeout, "timeout"
	case errors.As(err, &ee):
		res.Status, exit = CheckFail, ee.ExitCode()
	case err != nil: // could not start (no sh)
		res.Status, exit = CheckFail, -1
		_, _ = out.Write([]byte("\n" + err.Error() + "\n"))
	default:
		return res, nil
	}
	return res, map[string]any{
		"check": c.Name, "command": c.Run, "exit_code": exit, "duration": res.Duration,
		"output_tail": strings.ToValidUTF8(string(out.buf), ""), "note": c.Note,
	}
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	buf []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = slices.Clone(t.buf[over:])
	}
	return len(p), nil
}
