// Package cli wires the cobra command tree. It parses arguments and renders
// results; all logic lives in the domain packages.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/scripts"
)

// Streams are the process's standard streams.
type Streams struct {
	In     io.Reader
	Out    io.Writer
	Err    io.Writer
	OutFd  uintptr
	OutTTY bool
	InTTY  bool
}

// OSStreams returns the real standard streams.
func OSStreams() Streams {
	return Streams{
		In:     os.Stdin,
		Out:    os.Stdout,
		Err:    os.Stderr,
		OutFd:  os.Stdout.Fd(),
		OutTTY: isatty.IsTerminal(os.Stdout.Fd()),
		InTTY:  isatty.IsTerminal(os.Stdin.Fd()),
	}
}

// globals holds the global flags of one invocation.
type globals struct {
	targetModule string
	root         string
	format       string
	noColor      bool
	noRefresh    bool
	strictFresh  bool
	quiet        bool
	verbose      bool
}

// app is the per-invocation context shared by commands.
type app struct {
	io Streams
	g  globals
	// saidRemoved: the warning about a removed setting is printed once, though
	// a command may open the instance more than once.
	saidRemoved bool
}

// Output format names.
const (
	fmtJSON  = "json"
	fmtJSONL = "jsonl"
)

// cmdList is the shared `list` subcommand name.
const cmdList = "list"

// NowEnv overrides the clock (YYYY-MM-DD or RFC 3339) for reproducible
// output in tests, evals and golden files.
const NowEnv = "STRATA_NOW"

// now returns the current time, honoring STRATA_NOW.
func (a *app) now() time.Time {
	if v := os.Getenv(NowEnv); v != "" {
		for _, layout := range []string{time.RFC3339, time.DateOnly} {
			if t, err := time.Parse(layout, v); err == nil {
				return t
			}
		}
	}
	return time.Now()
}

// Main runs the CLI with args and returns the process exit code.
func Main(args []string, s Streams) (code int) {
	a := &app{io: s}
	defer func() {
		if r := recover(); r != nil {
			_, _ = fmt.Fprintf(s.Err, "strata: internal error: %v (hint: this is a bug — please report it with the command you ran)\n", r)
			code = fail.Runtime
		}
	}()
	root := a.rootCmd()
	root.SetArgs(args)
	root.SetIn(s.In)
	root.SetOut(s.Out)
	root.SetErr(s.Err)
	err := root.Execute()
	if err == nil {
		return fail.OK
	}
	err = classify(err)
	if !fail.IsSilent(err) {
		a.reportError(err)
	}
	return fail.CodeOf(err)
}

func (a *app) rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "strata",
		Short:         "Strata — a drop-in operating layer for Claude Code",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return fail.Wrap(fail.Usage, "see --help", err)
	})
	f := root.PersistentFlags()
	f.StringVar(&a.g.root, "root", "", "instance root (default: discovered)")
	f.StringVar(&a.g.format, "format", "", "output format: line|table|json|jsonl|md")
	f.BoolVar(&a.g.noColor, "no-color", false, "disable ANSI color")
	f.BoolVar(&a.g.noRefresh, "no-refresh", false, "skip index freshness check")
	f.BoolVar(&a.g.strictFresh, "strict-fresh", false, "wait for the index lock")
	f.BoolVarP(&a.g.quiet, "quiet", "q", false, "suppress non-essential stderr")
	f.BoolVarP(&a.g.verbose, "verbose", "v", false, "debug logging to stderr")
	help := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		help(cmd, args)
		a.warnFormat()
	})
	for _, add := range commandSet {
		cmd := add(a)
		switch cmd.Name() {
		case "capture", "file", "lint", "hubs":
			a.moduleTarget(cmd)
		}
		root.AddCommand(cmd)
	}
	return root
}

// commandSet lists constructors for the top-level commands; each command file
// appends to it from an init function, keeping this file free of churn.
var commandSet []func(*app) *cobra.Command

func register(f func(*app) *cobra.Command) { commandSet = append(commandSet, f) }

// cobraUsagePrefixes identify argument errors cobra reports as plain errors.
var cobraUsagePrefixes = []string{"unknown command", "required flag", "unknown flag", "unknown shorthand", "accepts ", "requires at least", "requires at most", "invalid argument", "flag needs", "if any flags in the group"}

// classify maps cobra's untyped usage errors to fail.Usage.
func classify(err error) error {
	if fail.CodeOf(err) != fail.Runtime {
		return err
	}
	msg := err.Error()
	for _, p := range cobraUsagePrefixes {
		if strings.HasPrefix(msg, p) {
			return fail.Wrap(fail.Usage, "see strata --help", err)
		}
	}
	return err
}

// renderedError keeps the exit status and stderr diagnostic after a partial
// result has already included the error on stdout.
type renderedError struct{ error }

func (e renderedError) Unwrap() error { return e.error }

func errorDetail(err error) map[string]any {
	if err == nil {
		return nil
	}
	return map[string]any{"message": err.Error(), "hint": fail.HintOf(err), "code": fail.CodeOf(err)}
}

// reportError prints err in the contract format:
// `strata: <what failed>: <why> (hint: <fix>)`.
func (a *app) reportError(err error) {
	msg := err.Error()
	hint := fail.HintOf(err)
	line := "strata: " + msg
	if hint != "" {
		line += " (hint: " + hint + ")"
	}
	_, _ = fmt.Fprintln(a.io.Err, line)
	if a.g.format == fmtJSON {
		var rendered renderedError
		if errors.As(err, &rendered) {
			return
		}
		detail := errorDetail(err)
		if we := (*scripts.WriteError)(nil); errors.As(err, &we) {
			detail["undeclared"], detail["script_exit"] = we.Paths, we.ScriptExit
			if len(we.Others) > 0 {
				detail["other_sessions"] = we.Others
			}
		}
		_ = json.NewEncoder(a.io.Out).Encode(map[string]any{"v": 1, "error": detail})
	}
}

// formatOr returns the --format value or def when unset, validating it
// against allowed.
func (a *app) formatOr(def string, allowed ...string) (string, error) {
	f := a.g.format
	if f == "" {
		return def, nil
	}
	for _, x := range allowed {
		if f == x {
			return f, nil
		}
	}
	return "", fail.New(fail.Usage, "use one of: "+strings.Join(allowed, ", "), "unsupported --format %q", f)
}
