//go:build !unix

package gates

import "os/exec"

// Keep CommandContext's single-process cancellation on other platforms.
func isolateGate(*exec.Cmd) {}
