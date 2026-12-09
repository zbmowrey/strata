package cli

import (
	"context"
	"slices"

	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/gates"
	"github.com/zbmowrey/strata/engine/internal/hooks"
	"github.com/zbmowrey/strata/engine/internal/knowledge"
	"github.com/zbmowrey/strata/engine/internal/render"
)

func init() { register(newFileCmd) }

func newFileCmd(a *app) *cobra.Command {
	var in knowledge.FileInput
	cmd := &cobra.Command{
		Use:   "file <inbox-item>",
		Short: "File an inbox item: merge it, make it a shard, defer it or drop it",
		Long: `File an inbox item before the session stops (docs/spec/14 §3). Choose one outcome:
  --into <id>                    you merged its content into <id> this session: its sources are
                                 appended, updated is bumped and the item is deleted (--note-only:
                                 record the sources without having edited <id>)
  --new <domain>/<topic>/<id>    create the shard from its type template, prefilled with the
                                 item's text, sources and tags (same duplicate check as new shard, including
                                 embedding similarity: a likely duplicate blocks; merge with --into <id>
                                 or pass --distinct-from <id> after review)
  --defer "<reason>"             leave it for the gardener with a reason
  --drop "<reason>"              not worth keeping: delete it (the reason goes to telemetry)
Prints the changed paths (hubs included), then the removed item.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, name := range []string{"defer", "drop"} {
				if f := cmd.Flags().Lookup(name); f.Changed && f.Value.String() == "" {
					return fail.New(fail.Usage, `--`+name+` "<reason>"`, "--%s needs a reason", name)
				}
			}
			return a.runFile(cmd.Context(), args[0], in)
		},
	}
	f := cmd.Flags()
	f.StringVar(&in.Into, "into", "", "merge: the shard (edited this session) the item's content went into")
	f.BoolVar(&in.NoteOnly, "note-only", false, "with --into: record the item's sources without having edited the shard")
	f.StringVar(&in.New.Path, "new", "", "create: <domain>/<topic>/<id> of the new shard")
	f.StringVar(&in.New.Type, "type", "", "with --new: shard type (default: the item's type)")
	shardFlags(cmd, &in.New)
	f.StringVar(&in.Defer, "defer", "", "leave the item for the gardener, with the reason")
	f.StringVar(&in.Drop, "drop", "", "delete the item, with the reason")
	return cmd
}

func (a *app) runFile(ctx context.Context, item string, in knowledge.FileInput) error {
	format, err := a.formatOr("line", "line", fmtJSON)
	if err != nil {
		return err
	}
	inst, err := a.instance()
	if err != nil {
		return err
	}
	rels, err := relPaths(inst.Root, []string{item})
	if err != nil {
		return err
	}
	in.Item = rels[0]
	if in.Into != "" && !in.NoteOnly {
		in.Own = ownWork(ctx, inst.Root)
	}
	st := knowledge.New(inst, a.now, a.tel(inst))
	if in.New.Path != "" {
		dense := a.dupeDense(ctx, inst)
		defer dense.close()
		st.WithDense(dense.store())
	}
	res, cands, err := st.File(in)
	a.reportCandidates(cands, err == nil)
	if err != nil {
		return err
	}
	hubs, err := st.RefreshHubs(ctx, res.Written)
	if err != nil {
		return err
	}
	res.Written = append(res.Written, hubs...)
	slices.Sort(res.Written)
	res.Written = slices.Compact(res.Written)
	if format == fmtJSON {
		return render.JSON(a.io.Out, struct {
			*knowledge.FileResult
			V int `json:"v"`
		}{res, 1})
	}
	return a.printPaths(append(slices.Clone(res.Written), res.Removed...)...)
}

// ownWork is the session's own work: the knowledge paths its hook state
// records, else (no state) the uncommitted files, else (not a git
// repository) nothing (docs/spec/14 §2).
func ownWork(ctx context.Context, root string) []string {
	if own, known := hooks.OwnWork(root, sessionID()); known {
		return own
	}
	changed, err := gates.Files(ctx, root, gates.SelectChanged, nil)
	if err != nil {
		return nil
	}
	return changed
}
