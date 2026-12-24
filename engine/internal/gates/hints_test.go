package gates

import (
	"strings"
	"testing"
)

// TestFixHintsWhereTheRuleDoesNot covers the findings whose message alone does
// not say what to do.
func TestFixHintsWhereTheRuleDoesNot(t *testing.T) {
	t.Parallel()
	fs, err := parseLines(Output{Stdout: []byte("a/b.go:1: \n"), Exit: 1}, &Gate{ID: "go-fmt", Mode: ModeFix, Desc: "formatting"})
	if err != nil || len(fs) != 1 || fs[0].FixHint != fixModeHint {
		t.Fatalf("fix-mode hint: %v %+v", err, fs)
	}
	if fs, err := parseExitcode(Output{Exit: 1}, &Gate{ID: "ruff-format", Mode: ModeFix}); err != nil || fs[0].FixHint != fixModeHint {
		t.Errorf("fix-mode exit hint: %v %+v", err, fs)
	}
	if f := goTestFinding("example.com/p", "", nil, nil); !strings.HasPrefix(f.FixHint, "run `go test example.com/p` from its module's directory") {
		t.Errorf("build hint: %q", f.FixHint)
	}
	if h := baselineHint(&Gate{ID: "x"}); !strings.Contains(h, "restore the x baseline file from git") {
		t.Errorf("baseline hint: %q", h)
	}
}
