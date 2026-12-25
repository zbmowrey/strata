package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/knowledge"
	"github.com/zbmowrey/strata/engine/internal/render"
)

func init() { register(newSourcesCmd) }

func newSourcesCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "sources", Short: "Maintain the sources that shards cite"}
	cmd.AddCommand(sourcesStampCmd(a))
	return cmd
}

func sourcesStampCmd(a *app) *cobra.Command {
	var in knowledge.StampInput
	cmd := &cobra.Command{
		Use:   "stamp [<id>…]",
		Short: "Record the content hash of the files a shard cites, after verifying it against them",
		Long: `Record, in each ` + "`kind: file`" + ` source of the given shards, the content hash of the cited
file as it is now, and set the source's ` + "`at`" + ` to today (docs/spec/02-knowledge.md §2.1). Run it
after you checked the shard against those files: from then on the garden plans reverify-drift
and search marks the shard (drifted) as soon as a file's content differs, the same day included.

Only the sources' hash and at change; updated and verified_at are yours to bump. A glob or brace
list gets one hash over all the files it names. Sources that do not name existing files are
skipped and counted: other kinds (not-file), placeholders, free text and globs that match nothing
(unresolvable), sets of over 64 files (too-many), missing files, directories, unreadable files or revs,
and files in a published package version (versioned: <name>@<semver>:<path> never changes).

--source <ref> stamps only the source with that ref (the text in the shard's frontmatter;
repeatable) and leaves the shard's other sources as they are.

--all stamps every live shard, for adopting hashes; it skips sources whose file has already
changed since the source was recorded (drifted): re-read those, then stamp them by id.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			in.IDs = args
			return a.runStamp(cmd.Context(), in)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&in.All, "all", false, "every live shard (skips already-drifted sources)")
	f.BoolVar(&in.MissingOnly, "missing-only", false, "only sources that have no hash yet")
	f.StringArrayVar(&in.Sources, "source", nil, "only the source with this ref, exactly as the frontmatter has it (repeatable; needs ids)")
	f.BoolVar(&in.KeepDates, "keep-dates", false, "record the hash without setting at to today")
	return cmd
}

// quietSkips are expected and not listed line by line.
var quietSkips = []string{knowledge.SkipNotFile, knowledge.SkipHasHash, knowledge.SkipVersioned}

func (a *app) runStamp(ctx context.Context, in knowledge.StampInput) error {
	format, err := a.formatOr("line", "line", fmtJSON)
	if err != nil {
		return err
	}
	st, err := a.store()
	if err != nil {
		return err
	}
	res, err := st.Stamp(ctx, in)
	if err != nil {
		return err
	}
	if format == fmtJSON {
		return render.JSON(a.io.Out, struct {
			*knowledge.StampResult
			V int `json:"v"`
		}{res, 1})
	}
	if err := a.printPaths(res.Written...); err != nil {
		return err
	}
	for _, d := range res.Details {
		if slices.Contains(quietSkips, d.Reason) {
			continue
		}
		if err := a.printf("skipped (%s) %s: %s\n", d.Reason, d.Shard, d.Ref); err != nil {
			return err
		}
	}
	return a.printf("%s\n", stampSummary(res))
}

func stampSummary(res *knowledge.StampResult) string {
	parts := []string{fmt.Sprintf("stamped %s in %s", render.Plural(res.Stamped, "source"), render.Plural(len(res.Written), "shard"))}
	if res.Unchanged > 0 {
		parts = append(parts, fmt.Sprintf("%d unchanged", res.Unchanged))
	}
	reasons := make([]string, 0, len(res.Skipped))
	total := 0
	for r, n := range res.Skipped {
		reasons = append(reasons, fmt.Sprintf("%s %d", r, n))
		total += n
	}
	if total > 0 {
		slices.Sort(reasons)
		parts = append(parts, fmt.Sprintf("%d skipped (%s)", total, strings.Join(reasons, ", ")))
	}
	return strings.Join(parts, " · ")
}
