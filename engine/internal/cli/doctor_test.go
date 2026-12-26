package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/doctor"
	"github.com/zbmowrey/strata/engine/internal/render"
)

// A narrow terminal wraps doctor's lines; it never drops a word.
func TestDoctorWrapsWholeMessage(t *testing.T) {
	t.Setenv("COLUMNS", "50")
	long := "/a/path/that/is/longer/than/the/whole/terminal/is/wide/config.toml"
	checks := []doctor.Check{
		{Name: "format", Status: doctor.Fail, Message: "the notes have format 2, this release knows format 1: a newer release is needed", Fix: "install the newest release"},
		{Name: "config", Status: doctor.OK, Message: "read " + long + " without a problem"},
		{Name: "index", Status: doctor.OK, Message: "fresh"},
	}
	var out bytes.Buffer
	a := &app{io: Streams{Out: &out}}
	if err := a.printDoctor(checks, "line"); err != nil {
		t.Fatal(err)
	}
	flat := render.OneLine(out.String())
	for _, want := range []string{
		"✗ format the notes have format 2, this release knows format 1: a newer release is needed → install the newest release",
		"✓ config read " + long + " without a problem",
		"✓ index fresh",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	indent := strings.Repeat(" ", 21)
	for _, l := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		if render.Runes(l) > 50 && strings.TrimSpace(l) != long {
			t.Errorf("line wider than the terminal: %q", l)
		}
		if strings.HasPrefix(l, " ") && (!strings.HasPrefix(l, indent) || strings.HasPrefix(l, indent+" ")) {
			t.Errorf("continuation not under the message: %q", l)
		}
	}
}
