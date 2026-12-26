package hooks

import (
	"io"

	"github.com/zbmowrey/strata/engine/internal/fail"
)

// Hook events named more than once.
const (
	preEdit      = "pre-edit"
	sessionStart = "session-start"
	stop         = "stop"
)

// otherFormat is every hook when this release may not use the notes
// (docs/spec/02-knowledge.md §12): the refusal of an edit or command stays,
// and the rest is one notice. Nothing is written.
func (h *handler) otherFormat(event string) int {
	msg := ""
	switch event {
	case preEdit:
		abs := h.in.EditPath()
		if rel, ok := h.rel(abs); ok {
			msg = h.guard(abs, rel)
		}
	case "pre-bash":
		msg = h.bashGuard()
	}
	if msg != "" {
		_, _ = io.WriteString(h.env.Err, msg+"\n")
		return fail.Blocking
	}
	return formatNotice(h.env, event, h.inst.FormatErr)
}

// formatNotice says that the hooks are off for notes of this format. Claude
// Code hides the stderr of a hook that exits 0, so session start tells the
// model, and pre-edit and stop tell the user.
func formatNotice(env Env, event string, err error) int {
	msg := "strata ⚠ " + err.Error() + ". Until then its index, gates and reminders are off here (" + fail.HintOf(err) + ")"
	switch event {
	case sessionStart:
		_, _ = io.WriteString(env.Out, msg+"\n")
	case preEdit, stop:
		_, _ = io.WriteString(env.Out, systemMessage(msg))
	}
	return warn(env, event, err)
}
