package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/hooks"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// The Stop hook ends a gate whose timeout blocks also once the loop guard has
// given up: a killed hook would report no gate at all. The finding is the same
// each time, so that the guard can count it.
func TestStopEndsGateWhoseTimeoutBlocks(t *testing.T) { //nolint:paralleltest // sets stopScanLimit
	old := stopScanLimit
	stopScanLimit = 300 * time.Millisecond
	defer func() { stopScanLimit = old }()
	dir := t.TempDir()
	testutil.WriteFile(t, dir, ".strata/config.toml", "")
	testutil.WriteFile(t, dir, ".strata/gates.toml", "[[gate]]\nid = \"slow\"\ncmd = [\"sleep\", \"20\"]\ntimeout = \"10s\"\ntimeout_blocks = true\n")
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	var hash string
	for _, canBlock := range []bool{true, false} {
		start := time.Now()
		gr, err := runHookGates(t.Context(), inst, hooks.GateRequest{Stage: "stop", Paths: []string{"a.txt"}, CanBlock: canBlock})
		if err != nil {
			t.Fatal(err)
		}
		if gr.Blocking != 1 || !strings.Contains(gr.Report, "slow/timeout") || time.Since(start) > 8*time.Second {
			t.Errorf("can block %v: %d blocking after %s\n%s", canBlock, gr.Blocking, time.Since(start), gr.Report)
		}
		if hash != "" && gr.Hash != hash {
			t.Error("the same timeout has another hash")
		}
		hash = gr.Hash
	}
}
