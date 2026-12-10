package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/render"
	"github.com/zbmowrey/strata/engine/internal/telemetry"
)

func init() { register(newTelemetryCmd) }

func newTelemetryCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "telemetry", Short: "Local telemetry (never transmitted): stats, a session's trail, prune and split"}
	cmd.AddCommand(newTelemetryStatsCmd(a), newTelemetryTrailCmd(a), newTelemetryPruneCmd(a), newTelemetrySplitCmd(a))
	return cmd
}

func newTelemetryStatsCmd(a *app) *cobra.Command {
	var since string
	cmd := &cobra.Command{
		Use:   "stats",
		Short: "Summarize local telemetry across its daily files: events, bash programs, searches and joined shows, hook latency, gate results",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			format, err := a.formatOr("line", "line", fmtJSON)
			if err != nil {
				return err
			}
			d, err := config.ParseDuration(since)
			if err != nil {
				return fail.Wrap(fail.Usage, "use a duration such as 30d, 12h or 90m", err)
			}
			inst, err := a.instance()
			if err != nil {
				return err
			}
			from := a.now().Add(-d.D())
			recs, err := telemetry.Read(inst, from)
			if err != nil {
				return err
			}
			st := telemetry.Summarize(recs)
			rolled, err := telemetry.Rolled(inst, from)
			if err != nil {
				return err
			}
			st.AddRolled(rolled)
			if format == fmtJSON {
				return render.JSON(a.io.Out, map[string]any{"v": 1, "since": from.UTC().Format(time.RFC3339), "stats": st})
			}
			return a.printTelemetryStats(st, since)
		},
	}
	cmd.Flags().StringVar(&since, "since", "30d", "window to summarize")
	return cmd
}

func (a *app) printTelemetryStats(st telemetry.Stats, since string) error {
	lines := []string{fmt.Sprintf("telemetry (last %s): %s · %s", since, render.Plural(st.Total, "event"), render.Plural(st.Sessions, "session"))}
	if len(st.Events) > 0 {
		lines = append(lines, "events      "+joinCounts(st.Events))
	}
	if st.Searches > 0 {
		lines = append(lines, fmt.Sprintf("search      %d searches · %d zero-result (%.1f%%)", st.Searches, st.ZeroResults, st.ZeroRate*100))
	}
	if st.Shows > 0 {
		lines = append(lines, fmt.Sprintf("show        %d shown · %d joined to a search (%.1f%%) · median rank %.0f", st.Shows, st.ShowsJoined, 100*float64(st.ShowsJoined)/float64(st.Shows), st.MedianRank))
	}
	if st.RolledDays > 0 {
		lines = append(lines, fmt.Sprintf("rolled up   days past retention, kept as counts: %d (%s)", st.RolledDays, render.Plural(st.RolledEvents, "event")))
	}
	if len(st.BashTop) > 0 {
		lines = append(lines, "bash top    "+joinCounts(st.BashTop))
	}
	for _, h := range st.Hooks {
		lines = append(lines, fmt.Sprintf("hook        %-14s n=%-5d p50 %.0f ms · p95 %.0f ms", h.Hook, h.N, h.P50, h.P95))
	}
	for _, g := range st.Gates {
		lines = append(lines, fmt.Sprintf("gate        %-14s pass %d · fail %d · other %d", g.Gate, g.Pass, g.Fail, g.Other))
	}
	w := a.width()
	for _, l := range lines {
		if err := a.printf("%s\n", render.Truncate(l, w)); err != nil {
			return err
		}
	}
	return nil
}

func joinCounts(cs []telemetry.Count) string {
	parts := make([]string, 0, len(cs))
	for _, c := range cs {
		parts = append(parts, fmt.Sprintf("%s %d", c.Name, c.N))
	}
	return strings.Join(parts, " · ")
}

func newTelemetryPruneCmd(a *app) *cobra.Command {
	var dry bool
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Apply [telemetry] retention: expired days become counts in rollup/YYYY-MM.json, their raw events are deleted",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			format, err := a.formatOr("line", "line", fmtJSON)
			if err != nil {
				return err
			}
			inst, err := a.instance()
			if err != nil {
				return err
			}
			rep, err := telemetry.Prune(inst, a.now(), dry)
			if err != nil {
				return err
			}
			if format == fmtJSON {
				return render.JSON(a.io.Out, map[string]any{"v": 1, "dry_run": dry, "prune": rep})
			}
			if dry {
				return a.printPruneDry(rep)
			}
			if !a.g.quiet {
				_, _ = fmt.Fprintf(a.io.Err, "strata: pruned %s\n", render.Plural(rep.Events, "telemetry event"))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dry, "dry-run", false, "list what would be rolled up and deleted; write nothing")
	return cmd
}

func (a *app) printPruneDry(rep telemetry.PruneReport) error {
	if rep.Cutoff == "" {
		return a.printf("retention is off: nothing would be pruned\n")
	}
	if err := a.printf("would prune %s before %s (days kept as counts: %d)\n", render.Plural(rep.Events, "event"), rep.Cutoff, len(rep.Days)); err != nil {
		return err
	}
	for _, f := range rep.Deleted {
		if err := a.printf("delete   %s\n", f); err != nil {
			return err
		}
	}
	for _, f := range rep.Rewritten {
		if err := a.printf("rewrite  %s\n", f); err != nil {
			return err
		}
	}
	return nil
}

func newTelemetrySplitCmd(a *app) *cobra.Command {
	var dry bool
	cmd := &cobra.Command{
		Use:   "split",
		Short: "Rewrite monthly telemetry files (YYYY-MM.jsonl, written by older engines) as daily files; optional, readers take both",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			format, err := a.formatOr("line", "line", fmtJSON)
			if err != nil {
				return err
			}
			inst, err := a.instance()
			if err != nil {
				return err
			}
			files, err := telemetry.Split(inst, dry)
			if err != nil {
				return err
			}
			if format == fmtJSON {
				return render.JSON(a.io.Out, map[string]any{"v": 1, "dry_run": dry, "files": files})
			}
			verb := "split"
			if dry {
				verb = "would split"
			}
			for _, f := range files {
				span := ""
				if len(f.Days) > 0 {
					span = fmt.Sprintf(" (%s to %s)", f.Days[0], f.Days[len(f.Days)-1])
				}
				if err := a.printf("%s %s: %s into %s%s, %d undated\n", verb, f.File, render.Plural(f.Lines, "line"), render.Plural(len(f.Days), "daily file"), span, f.Undated); err != nil {
					return err
				}
			}
			if len(files) == 0 {
				return a.printf("no monthly files\n")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dry, "dry-run", false, "list the daily files each monthly file would become; write nothing")
	return cmd
}

func newTelemetryTrailCmd(a *app) *cobra.Command {
	var since string
	cmd := &cobra.Command{
		Use:   "trail [<session>]",
		Short: "One session's searches in time order, each with the documents then shown from it (id and rank), for debugging",
		Long: `Print one session's joined search-and-show trail. <session> is a session id or a prefix of
one; without it the current session (STRATA_SESSION, CLAUDE_SESSION_ID, CLAUDE_CODE_SESSION_ID)
is used. Each search line has its time (UTC), query id, hit count and query; under it, the
documents shown from that search with their rank in its listing. Shows no search listed come
last. Shows logged by older engines carry no join and are placed by the session's latest
earlier search whose top ids list them (marked "inferred").`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			format, err := a.formatOr("line", "line", fmtJSON)
			if err != nil {
				return err
			}
			d, err := config.ParseDuration(since)
			if err != nil {
				return fail.Wrap(fail.Usage, "use a duration such as 30d, 12h or 90m", err)
			}
			inst, err := a.instance()
			if err != nil {
				return err
			}
			prefix := a.tel(inst).Session()
			if len(args) == 1 {
				prefix = args[0]
			}
			if prefix == "" {
				return fail.New(fail.Usage, "pass a session id or a prefix of one", "no session given and none in the environment")
			}
			recs, err := telemetry.Read(inst, a.now().Add(-d.D()), "search", "show")
			if err != nil {
				return err
			}
			sessions := telemetry.SessionsMatching(recs, prefix)
			switch {
			case len(sessions) == 0:
				return fail.New(fail.Partial, "widen --since, or check the id with `strata telemetry stats`", "no search or show events for session %q in the last %s", prefix, since)
			case len(sessions) > 1:
				return fail.New(fail.Usage, "give more of the id", "%q matches %s: %s", prefix, render.Plural(len(sessions), "session"), strings.Join(sessions, ", "))
			}
			tr := telemetry.BuildTrail(recs, sessions[0])
			if format == fmtJSON {
				return render.JSON(a.io.Out, map[string]any{"v": 1, "trail": tr})
			}
			return a.printTrail(tr)
		},
	}
	cmd.Flags().StringVar(&since, "since", "7d", "how far back to read")
	return cmd
}

const trailClock = "01-02 15:04:05"

func (a *app) printTrail(tr telemetry.Trail) error {
	opened := 0
	for _, s := range tr.Searches {
		opened += len(s.Opened)
	}
	if err := a.printf("session %s · %d searches · %d shown from a search · %d shown otherwise\n", tr.Session, len(tr.Searches), opened, len(tr.Unjoined)); err != nil {
		return err
	}
	for _, s := range tr.Searches {
		qid := "-"
		if s.QID != "" {
			qid = "q:" + s.QID
		}
		if err := a.printf("%s  %-7s  %3d hits  %q\n", s.At.UTC().Format(trailClock), qid, s.NResults, s.Query); err != nil {
			return err
		}
		for _, o := range s.Opened {
			rank := "not in its listing"
			if o.Rank > 0 {
				rank = fmt.Sprintf("rank %d", o.Rank)
			}
			if err := a.printf("    → %s  %s  +%s  (%s)\n", o.ID, rank, o.At.Sub(s.At).Round(time.Second), o.How); err != nil {
				return err
			}
		}
	}
	for _, o := range tr.Unjoined {
		if err := a.printf("%s  shown, in no search of this session: %s\n", o.At.UTC().Format(trailClock), o.ID); err != nil {
			return err
		}
	}
	return nil
}
