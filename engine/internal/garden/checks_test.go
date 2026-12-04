package garden

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func checkInstance(t *testing.T, checks ...config.Check) *config.Instance {
	t.Helper()
	inst, err := config.Open(testutil.CopyFixture(t, "instance-basic"), "")
	if err != nil {
		t.Fatal(err)
	}
	for i := range checks {
		if checks[i].Timeout.Seconds == 0 {
			checks[i].Timeout = config.DefaultCheckTimeout
		}
		if checks[i].Priority == "" {
			checks[i].Priority = Medium
		}
	}
	inst.Config.Garden.Checks = checks
	return inst
}

func TestInstanceChecksPlanTasks(t *testing.T) {
	t.Parallel()
	inst := checkInstance(t,
		config.Check{Name: "passes", Run: `test "$STRATA_GARDEN" = 1 && test "$STRATA_NO_AUTOLAUNCH" = 1 && test -d .strata`},
		config.Check{Name: "fails", Run: "echo boom; echo oops >&2; exit 3", Priority: High, Note: "fix the labels"},
		config.Check{Name: "hangs", Run: "sleep 30", Timeout: config.Duration{Seconds: 1}},
		config.Check{Name: "noisy", Run: `i=0; while [ $i -lt 300 ]; do echo "line $i of noise"; i=$((i+1)); done; echo LAST; exit 1`},
	)
	p, err := Run(context.Background(), inst, Options{Now: now, Apply: true, Plan: true})
	if err != nil {
		t.Fatal(err)
	}
	status := map[string]string{}
	for _, c := range p.Checks {
		status[c.Name] = c.Status
	}
	if status["passes"] != CheckPass || status["fails"] != CheckFail || status["hangs"] != CheckTimeout || status["noisy"] != CheckFail {
		t.Fatalf("statuses %v", status)
	}
	tasks := map[string]Task{}
	for _, tk := range p.Tasks {
		if tk.Type == InstanceCheck {
			tasks[tk.ID] = tk
		}
	}
	if len(tasks) != 3 || p.Counts[InstanceCheck] != 3 {
		t.Fatalf("instance-check tasks %v", tasks)
	}
	f := tasks["instance-check:check:fails"]
	ev := f.Evidence
	if f.Class != ClassValidation || f.Risk != High || f.SuggestedAction != "fix the labels" ||
		ev["check"] != "fails" || ev["exit_code"] != 3 || ev["note"] != "fix the labels" ||
		ev["command"] != "echo boom; echo oops >&2; exit 3" || ev["output_tail"] != "boom\noops\n" || ev["duration"] == "" {
		t.Errorf("fails task %+v", f)
	}
	if h := tasks["instance-check:check:hangs"]; h.Evidence["exit_code"] != "timeout" || h.Risk != Medium {
		t.Errorf("hangs task %+v", h)
	}
	tail, _ := tasks["instance-check:check:noisy"].Evidence["output_tail"].(string)
	if len(tail) != checkOutputTail || tail == "" || !strings.HasSuffix(tail, "LAST\n") || strings.Contains(tail, "line 0 of") {
		t.Errorf("noisy tail %d bytes: %q…", len(tail), tail[:min(40, len(tail))])
	}
	raw, err := os.ReadFile(inst.Path(PlanFile))
	if err != nil || !strings.Contains(string(raw), `"exit_code": "timeout"`) {
		t.Errorf("plan file: %v", err)
	}
}

func TestInstanceChecksNotRunOutsidePlan(t *testing.T) {
	t.Parallel()
	inst := checkInstance(t, config.Check{Name: "marker", Run: "touch ran; exit 1"})
	// --auto: no analyses at all.
	p, err := Run(context.Background(), inst, Options{Now: now, Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Checks) != 0 {
		t.Errorf("--auto listed checks: %+v", p.Checks)
	}
	// The read-only analysis lists the check without running it.
	if p, err = Run(context.Background(), inst, Options{Now: now, Plan: true}); err != nil {
		t.Fatal(err)
	}
	if len(p.Checks) != 1 || p.Checks[0].Status != CheckNotRun || p.Counts[InstanceCheck] != 0 {
		t.Errorf("read-only analysis: %+v", p.Checks)
	}
	if _, err := os.Stat(inst.Path("ran")); !os.IsNotExist(err) {
		t.Fatal("check ran outside --plan")
	}
}
