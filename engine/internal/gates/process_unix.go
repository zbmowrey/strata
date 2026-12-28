//go:build unix

package gates

import (
	"os/exec"
	"syscall"
)

// Like garden, give each tool a private group so cancellation reaches
// scanners started by a shell wrapper, even if they ignore SIGTERM.
func isolateGate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Cancel can still race reaping briefly. Never signal the group after Wait returns.
	cmd.Cancel = func() error {
		if syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
