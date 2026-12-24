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
	if err != nil || len(fs) != 1 || !strings.Contains(fs[0].FixHint, "strata check --fix") {
		t.Fatalf("fix-mode hint: %v %+v", err, fs)
	}
	if f := goTestFinding("example.com/p", "", nil, nil); f.FixHint != "run `go test example.com/p` to see the failure" {
		t.Errorf("build hint: %q", f.FixHint)
	}
	if h := baselineHint(&Gate{ID: "x"}); !strings.Contains(h, "strata gates baseline x --accept") {
		t.Errorf("baseline hint: %q", h)
	}
}
