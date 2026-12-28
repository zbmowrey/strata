//go:build unix

package gates

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestGateStopsScannerTree(t *testing.T) {
	t.Parallel()
	inst, _ := repo(t, map[string]string{slowFile: "x\n"})
	r := &Runner{Inst: inst}
	scanner := tool(t, "gitleaks", `sleep 10 &
echo "$1 $$ $!" > pids
wait`)
	wrapper := tool(t, "wrapper", `"$1" "$$" &
wait`)
	g := &Gate{Timeout: "2s", Parser: ParserGitleaks}
	status, _ := r.invoke(t.Context(), g, []string{wrapper, scanner}, child{})
	if status != StatusTimeout {
		t.Errorf("status %s, want %s", status, StatusTimeout)
	}
	raw, err := os.ReadFile(filepath.Join(inst.Root, "pids"))
	if err != nil {
		t.Fatal(err)
	}
	var wrapperPID, scannerPID, childPID int
	_, err = fmt.Sscan(string(raw), &wrapperPID, &scannerPID, &childPID)
	if err != nil || wrapperPID <= 1 || scannerPID <= 1 || childPID <= 1 {
		t.Fatalf("invalid pids %q", raw)
	}
	for _, pid := range []int{wrapperPID, scannerPID, childPID} {
		deadline := time.Now().Add(2 * time.Second)
		for !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			if time.Now().After(deadline) {
				t.Errorf("pid %d survived timeout", pid)
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}
