package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/lint"
	"github.com/zbmowrey/strata/engine/internal/render"
)

func init() { register(newLintCmd) }

func newLintCmd(a *app) *cobra.Command {
	var fix bool
	var kinds []string
	var stage string
	cmd := &cobra.Command{
		Use:   "lint [paths…]",
		Short: "Validate knowledge, manifests, projects and links",
		RunE: func(_ *cobra.Command, args []string) error {
			format, err := a.formatOr("line", "line", fmtJSON, fmtJSONL)
			if err != nil {
				return err
			}
			inst, err := a.instance()
			if err != nil {
				return err
			}
			if !slices.Contains(lintStages, stage) {
				return fail.New(fail.Usage, "stages: "+strings.Join(lintStages, ", "), "unknown stage %q", stage)
			}
			opt := lint.Options{Fix: fix, Stage: stage}
			for _, k := range kinds {
				if !validKind(k) {
					return fail.New(fail.Usage, "kinds: shard, hub, inbox, question, script, playbook, project", "unknown kind %q", k)
				}
				opt.Kinds = append(opt.Kinds, corpus.Kind(k))
			}
			if opt.Paths, err = relPaths(inst.Root, args); err != nil {
				return err
			}
			rep, err := lint.Run(inst, opt)
			if err != nil {
				return err
			}
			return a.printLint(rep, format)
		},
	}
	cmd.Flags().BoolVar(&fix, "fix", false, "apply safe content-preserving fixes")
	cmd.Flags().StringSliceVar(&kinds, "kind", nil, "only lint these kinds")
	cmd.Flags().StringVar(&stage, "stage", lint.StageCI, "severity of the write-time rules: edit|stop|commit|ci (docs/spec/14 §2)")
	return cmd
}

// lintStages are the stages `strata lint --stage` accepts. Without session
// state the stop stage treats every linted file as own work.
var lintStages = []string{lint.StageEdit, lint.StageStop, lint.StageCommit, lint.StageCI}

func validKind(k string) bool {
	for _, x := range corpus.Kinds {
		if string(x) == k {
			return true
		}
	}
	return false
}

// qualifyHints makes the commands in rep's hints name the --module store and
// returns the matching lint --fix command.
func (a *app) qualifyHints(rep *lint.Report) string {
	const fix = "strata lint --fix"
	if a.g.targetModule == "" {
		return fix
	}
	suffix := " --module " + a.g.targetModule
	for i := range rep.Findings {
		f := &rep.Findings[i]
		switch f.Rule {
		case lint.RuleUnfiled:
			cmd := "strata file " + f.File
			f.FixHint = strings.Replace(f.FixHint, cmd, cmd+suffix, 1)
		case lint.RuleHubsStale:
			f.FixHint = strings.Replace(f.FixHint, "strata hubs", "strata hubs"+suffix, 1)
		case lint.RuleAlias:
			f.FixHint = strings.Replace(f.FixHint, fix, fix+suffix, 1)
		}
	}
	return fix + suffix
}

func (a *app) printLint(rep *lint.Report, format string) error {
	fixCmd := a.qualifyHints(rep)
	errs, warns := finding.Count(rep.Findings)
	switch format {
	case fmtJSON:
		if err := render.JSON(a.io.Out, map[string]any{"v": 1, "checked": rep.Checked, "errors": errs, "warnings": warns, "fixed": nonNil(rep.Fixed), "findings": nonNil(rep.Findings)}); err != nil {
			return err
		}
	case fmtJSONL:
		if err := render.JSONL(a.io.Out, rep.Findings); err != nil {
			return err
		}
	default:
		for _, f := range rep.Fixed {
			if _, err := fmt.Fprintln(a.io.Out, "fixed "+f); err != nil {
				return err
			}
		}
		if err := render.Findings(a.io.Out, rep.Findings); err != nil {
			return err
		}
		if !a.g.quiet {
			_, _ = fmt.Fprintf(a.io.Err, "strata lint: %s checked · %s · %s\n", render.Plural(rep.Checked, "file"), render.Plural(errs, "error"), render.Plural(warns, "warning"))
		}
	}
	if errs > 0 {
		return &fail.Error{Code: fail.Blocking, Err: fmt.Errorf("lint found %s", render.Plural(errs, "error")), Hint: "fix the findings above; `" + fixCmd + "` applies safe fixes"}
	}
	return nil
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
