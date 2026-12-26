package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/doctor"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/render"
)

func init() { register(newDoctorCmd) }

var doctorMarks = map[string]string{doctor.OK: "✓", doctor.Warn: "⚠", doctor.Fail: "✗", doctor.Info: "ℹ"}

func newDoctorCmd(a *app) *cobra.Command {
	var fix bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check the instance's health (--fix applies safe fixes)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			format, err := a.formatOr("line", "line", fmtJSON)
			if err != nil {
				return err
			}
			inst, err := a.open(config.OpenAnyFormat)
			if err != nil {
				return err
			}
			checks := doctor.Run(cmd.Context(), inst, doctor.Options{Now: a.now, Fix: fix, PluginsFile: doctor.DefaultPluginsFile()})
			if err := a.printDoctor(checks, format); err != nil {
				return err
			}
			if doctor.Worst(checks) == doctor.Fail {
				return fail.Silent(fail.Blocking)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&fix, "fix", false, "regenerate managed blocks, install the git hook, clear a stale garden lock")
	return cmd
}

// doctorNameWidth is the column of check names in the line format.
const doctorNameWidth = 18

func (a *app) printDoctor(checks []doctor.Check, format string) error {
	if format == fmtJSON {
		return render.JSON(a.io.Out, map[string]any{"v": 1, "status": doctor.Worst(checks), "checks": checks})
	}
	w := a.width()
	for _, c := range checks {
		mark := doctorMarks[c.Status]
		if c.Fixed {
			mark = "✓"
		}
		head := mark + " " + render.PadKeep(c.Name, doctorNameWidth) + " "
		text := c.Message
		if c.Fix != "" && !c.Fixed {
			text += " → " + c.Fix
		}
		if err := a.printf("%s\n", wrapUnder(head, text, w)); err != nil {
			return err
		}
	}
	return nil
}

// wrapUnder puts text after head and wraps it at spaces to width runes, with
// the next lines indented to where text starts. Nothing is dropped: a word
// longer than a line, such as a path, stays whole on a line of its own.
func wrapUnder(head, text string, width int) string {
	indent := strings.Repeat(" ", render.Runes(head))
	var b strings.Builder
	b.WriteString(head)
	col := render.Runes(head)
	for i, word := range strings.Fields(text) {
		n := render.Runes(word)
		switch {
		case i == 0:
		case col+1+n > width:
			b.WriteString("\n" + indent)
			col = len(indent)
		default:
			b.WriteString(" ")
			col++
		}
		b.WriteString(word)
		col += n
	}
	return b.String()
}
