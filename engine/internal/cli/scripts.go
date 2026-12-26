package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/hooks"
	"github.com/zbmowrey/strata/engine/internal/render"
	"github.com/zbmowrey/strata/engine/internal/scripts"
)

func init() {
	register(newRunCmd)
	register(newScriptsCmd)
	registerNew(newScriptCmd)
}

func newScriptCmd(a *app) *cobra.Command {
	var runtime string
	cmd := &cobra.Command{
		Use:   "script <domain>/<name>",
		Short: "Scaffold a script: manifest (TODOs fail lint until filled), entry point, failing test",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			inst, err := a.instance()
			if err != nil {
				return err
			}
			domain, name, ok := strings.Cut(args[0], "/")
			if !ok || strings.Contains(name, "/") {
				return fail.New(fail.Usage, "use strata new script <domain>/<name>", "bad script path %q", args[0])
			}
			created, err := scripts.Scaffold(cmd.Context(), inst, scripts.NewOptions{Domain: domain, Name: name, Runtime: runtime})
			for _, p := range created {
				if perr := a.printf("%s\n", p); perr != nil {
					return perr
				}
			}
			return err
		},
	}
	cmd.Flags().StringVar(&runtime, "runtime", "", "go | python | rust — pick by purpose (default from [scripts] default_runtime)")
	return cmd
}

func newRunCmd(a *app) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "run <id> [--yes] [-- args…]",
		Short: "Run a catalogued script under its side-effect policy",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			inst, err := a.instance()
			if err != nil {
				return err
			}
			if err := refuseModuleRun(inst, args[0]); err != nil {
				return err
			}
			s, err := scripts.Find(inst, args[0])
			if err != nil {
				return err
			}
			_, err = scripts.Run(cmd.Context(), inst, s, scripts.RunOptions{
				Args: args[1:], Yes: yes, Stdin: a.io.In, Stdout: a.io.Out, Stderr: a.io.Err, Tel: a.tel(inst),
				EditedBy: hooks.EditsByOthers(inst, sessionID()),
			})
			return err
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm running a destructive script")
	return cmd
}

func newScriptsCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "scripts", Short: "List, build and catalog scripts"}
	cmd.AddCommand(newScriptsListCmd(a), newScriptsBuildCmd(a), newScriptsInstallCmd(a), newScriptsRollbackCmd(a), newScriptsCatalogCmd(a))
	return cmd
}

func newScriptsListCmd(a *app) *cobra.Command {
	var domain, side string
	cmd := &cobra.Command{
		Use:   cmdList,
		Short: "List scripts (id, side effect, runtime, summary)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			format, err := a.formatOr("line", "line", fmtJSON, fmtJSONL)
			if err != nil {
				return err
			}
			inst, err := a.instance()
			if err != nil {
				return err
			}
			all, err := scripts.Load(inst)
			if err != nil {
				return err
			}
			var rows []scriptRow
			for _, s := range all {
				if (domain == "" || s.Domain == domain) && (side == "" || s.SideEffect == side) {
					rows = append(rows, scriptRow{ID: s.ID, Domain: s.Domain, SideEffect: s.SideEffect, Runtime: s.Runtime, Status: s.Status, Summary: s.Summary, Path: s.Dir + "/"})
				}
			}
			return a.printScripts(rows, format)
		},
	}
	cmd.Flags().StringVar(&domain, "domain", "", "only this domain")
	cmd.Flags().StringVar(&side, "side", "", "only this side-effect class")
	return cmd
}

type scriptRow struct {
	ID         string `json:"id"`
	Domain     string `json:"domain"`
	SideEffect string `json:"side_effect"`
	Runtime    string `json:"runtime"`
	Status     string `json:"status"`
	Summary    string `json:"summary"`
	Path       string `json:"path"`
}

func (a *app) printScripts(rows []scriptRow, format string) error {
	switch format {
	case fmtJSON:
		return render.JSON(a.io.Out, map[string]any{"v": 1, "scripts": nonNil(rows)})
	case fmtJSONL:
		return render.JSONL(a.io.Out, rows)
	}
	idW := 8
	for _, r := range rows {
		idW = max(idW, render.Runes(r.ID))
	}
	for _, r := range rows {
		prefix := fmt.Sprintf("%s  %s  %s  ", render.PadKeep(r.ID, min(idW, 40)), render.Pad(r.SideEffect, 12), render.Pad(r.Runtime, 6))
		text := r.Summary
		if r.Status == "deprecated" || r.Status == "draft" {
			text = "(" + r.Status + ") " + text
		}
		if err := a.printf("%s\n", strings.TrimRight(prefix+render.Truncate(render.OneLine(text), a.width()-render.Runes(prefix)), " ")); err != nil {
			return err
		}
	}
	return nil
}

func newScriptsBuildCmd(a *app) *cobra.Command {
	var all, force bool
	cmd := &cobra.Command{
		Use:   "build [<id>…|--all]",
		Short: "Prebuild compiled (Go, Rust) scripts into the cache (.strata/bin)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) > 0) {
				return fail.New(fail.Usage, "pass script ids or --all", "nothing to build")
			}
			inst, err := a.instance()
			if err != nil {
				return err
			}
			list, err := scripts.Load(inst)
			if err != nil {
				return err
			}
			targets, err := buildTargets(list, args, all)
			if err != nil {
				return err
			}
			for i := range targets {
				if err := a.buildOne(cmd.Context(), inst, &targets[i], force, all); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "build every compiled (Go, Rust) script")
	cmd.Flags().BoolVar(&force, "force", false, "rebuild even when the cache is current")
	return cmd
}

// buildTargets selects compiled scripts by id (or all of them).
func buildTargets(list []scripts.Script, ids []string, all bool) ([]scripts.Script, error) {
	var out []scripts.Script
	if all {
		for _, s := range list {
			if scripts.Compiled(s.Runtime) {
				out = append(out, s)
			}
		}
		return out, nil
	}
	for _, id := range ids {
		found := false
		for _, s := range list {
			if s.ID == id {
				out, found = append(out, s), true
				break
			}
		}
		if !found {
			return nil, fail.New(fail.Usage, "see `strata scripts list`", "no script with id %q", id)
		}
	}
	return out, nil
}

// buildOne builds one target and prints its state. Bulk (--all) skips pinned
// scripts; naming one explicitly reaches Build, which refuses it.
func (a *app) buildOne(ctx context.Context, inst *config.Instance, s *scripts.Script, force, bulk bool) error {
	if s.Pinned() && bulk {
		return a.printf("%s\tpinned (skipped; use scripts install)\n", s.ID)
	}
	res, err := scripts.Build(ctx, inst, s, force)
	if err != nil {
		return err
	}
	state := "cached"
	if res.Built {
		state = "built"
	}
	return a.printf("%s\t%s\n", res.ID, state)
}

func newScriptsInstallCmd(a *app) *cobra.Command {
	var cand, sha string
	cmd := &cobra.Command{
		Use:   "install <id> --candidate DIR --sha256 HASH",
		Short: "Install a verified candidate binary for a pinned (build: pinned) script",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			inst, s, err := a.pinnedTarget(args[0])
			if err != nil {
				return err
			}
			if cand == "" {
				return fail.New(fail.Usage, "pass the candidate directory holding manifest.json", "--candidate is required")
			}
			res, err := scripts.Install(inst, s, cand, sha)
			if err != nil {
				return err
			}
			return a.printResult("installed", res)
		},
	}
	cmd.Flags().StringVar(&cand, "candidate", "", "directory with the candidate's manifest.json and binary")
	cmd.Flags().StringVar(&sha, "sha256", "", "expected binary sha256, taken from the candidate's verification (required)")
	return cmd
}

func newScriptsRollbackCmd(a *app) *cobra.Command {
	var sha string
	cmd := &cobra.Command{
		Use:   "rollback <id> [--sha256 HASH]",
		Short: "Restore the previous (or a named retained) binary of a pinned script",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			inst, s, err := a.pinnedTarget(args[0])
			if err != nil {
				return err
			}
			res, err := scripts.Rollback(inst, s, sha)
			if err != nil {
				return err
			}
			return a.printResult("rolled-back", res)
		},
	}
	cmd.Flags().StringVar(&sha, "sha256", "", "retained binary to restore (default: the recorded previous one)")
	return cmd
}

func (a *app) pinnedTarget(id string) (*config.Instance, *scripts.Script, error) {
	inst, err := a.instance()
	if err != nil {
		return nil, nil, err
	}
	s, err := scripts.Find(inst, id)
	if err != nil {
		return nil, nil, err
	}
	return inst, s, nil
}

func (a *app) printResult(verb string, r scripts.InstallResult) error {
	prev := r.Previous
	if prev == "" {
		prev = "none"
	}
	if r.Unchanged {
		verb = "unchanged"
	}
	return a.printf("%s\t%s\t%s\tprevious=%s\n", r.ID, verb, r.SHA256, prev)
}

func newScriptsCatalogCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "catalog",
		Short: "Regenerate scripts/CATALOG.md (per-domain catalogs above [scripts] catalog_split_at)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			inst, err := a.instance()
			if err != nil {
				return err
			}
			changed, err := scripts.WriteCatalog(inst)
			for _, p := range changed {
				if perr := a.printf("%s\n", p); perr != nil {
					return perr
				}
			}
			return err
		},
	}
}
