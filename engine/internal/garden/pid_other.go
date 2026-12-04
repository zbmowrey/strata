//go:build !unix

package garden

import (
	"os/exec"
	"syscall"
)

// groupAttr: no process groups here; only the shell itself is stopped.
func groupAttr() *syscall.SysProcAttr { return nil }

// killGroup stops the child.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// pidAlive cannot probe processes here; the lease ttl decides liveness.
func pidAlive(int) bool { return true }

// terminate is unsupported here; a hung holder is left to its ttl.
func terminate(int) {}
