package cli

import (
	"context"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/render"
	"github.com/zbmowrey/strata/engine/internal/search"
)

func init() { register(newFlagCmd) }

// Flag kinds. The first three are a reader's report; "resolved" is the
// gardener's (or any fixer's) record that the reports were dealt with.
const (
	flagUnclear     = "unclear"
	flagContradicts = "contradicts"
	flagStale       = "stale"
	flagResolved    = "resolved"
)

var flagKinds = []string{flagUnclear, flagContradicts, flagStale, flagResolved}

// maxFlagWhy caps the stored reason: a flag is one line, not a note.
const maxFlagWhy = 300

// flagArgs validates a flag's kind and reason (the reason collapsed to one line).
func flagArgs(args []string) (kind, why string, err error) {
	kind, why = args[1], strings.Join(strings.Fields(strings.Join(args[2:], " ")), " ")
	if !slices.Contains(flagKinds, kind) {
		return "", "", fail.New(fail.Usage, "kinds: unclear (hard to act on, or contradicts itself), contradicts (another document says otherwise), stale (out of date), resolved (the reports were dealt with)", "unknown flag kind %q", kind)
	}
	if why == "" {
		return "", "", fail.New(fail.Usage, "say why in a few words", "no reason given")
	}
	if len(why) > maxFlagWhy {
		why = why[:maxFlagWhy]
	}
	return kind, why, nil
}

// recordFlag resolves raw to a document id and appends the flag event.
func (a *app) recordFlag(ctx context.Context, raw, kind, why string) (string, error) {
	inst, ix, err := a.openIndex(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = ix.Close() }()
	if !inst.Config.Telemetry.Enabled {
		return "", fail.New(fail.Runtime, "flags are stored in local telemetry: set [telemetry] enabled = true, or fix the document now", "telemetry is off, so the flag cannot be recorded")
	}
	res, err := search.New(ix).Show(ctx, inst.Root, search.ShowRequest{IDs: []string{raw}, Mode: search.ShowMeta, Today: a.now()})
	if err != nil {
		return "", err
	}
	if len(res.Missing) > 0 || len(res.Docs) == 0 {
		return "", fail.New(fail.Usage, "flag a document by its id (strata search finds it)", "no document with id %q", raw)
	}
	id := res.Docs[0].ID
	return id, a.tel(inst).Emit("flag", map[string]any{"id": id, "kind": kind, "why": why})
}

// newFlagCmd is `strata flag`: a reader's one-line, non-blocking report on a
// document (docs/spec/07-gardener.md §2, review-flag). It writes a telemetry
// event the gardener turns into a task; it never edits the document and
// never involves the human (that is `strata questions ask`).
func newFlagCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   `flag <id> unclear|contradicts|stale|resolved "<why>"`,
		Short: "Report a document that reads unclear, contradicts another or looks stale (the gardener reviews it; nothing is blocked)",
		Args:  cobra.MinimumNArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			format, err := a.formatOr("line", "line", fmtJSON)
			if err != nil {
				return err
			}
			kind, why, err := flagArgs(args)
			if err != nil {
				return err
			}
			id, err := a.recordFlag(cmd.Context(), args[0], kind, why)
			if err != nil {
				return err
			}
			if format == fmtJSON {
				return render.JSON(a.io.Out, map[string]any{"v": 1, "id": id, "kind": kind, "why": why})
			}
			msg := "flagged " + id + " (" + kind + "): recorded for the gardener; nothing is blocked"
			if kind == flagResolved {
				msg = "resolved " + id + ": earlier flags on it are closed"
			}
			return a.printf("%s\n", msg)
		},
	}
}
