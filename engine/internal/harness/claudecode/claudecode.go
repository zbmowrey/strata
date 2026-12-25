// Package claudecode drives Claude Code behind the harness port: it builds the
// `claude` command line and reads its stream-json output.
package claudecode

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/harness"
	"github.com/zbmowrey/strata/engine/internal/setup"
)

// ExecFunc runs one headless session in dir and returns its stream-json.
type ExecFunc func(ctx context.Context, dir string, args, env []string) ([]byte, error)

// Runner is the harness.Runner for Claude Code.
type Runner struct {
	Exec      ExecFunc // default: Exec("")
	PluginDir string   // passed as --plugin-dir when set
}

var _ harness.Runner = Runner{}

// Setup runs `strata init`, whose hooks, allowlist and CLAUDE.md are Claude Code's.
func (Runner) Setup(ctx context.Context, dir string, opt setup.Options) error {
	_, err := setup.Init(ctx, dir, opt)
	return err
}

// Run runs one `claude -p` session.
func (r Runner) Run(ctx context.Context, req harness.Request) (*harness.Trace, error) {
	run := r.Exec
	if run == nil {
		run = Exec("")
	}
	out, err := run(ctx, req.Dir, r.Args(req), req.Env)
	return Parse(out), err
}

// Args is the command line for req, without the program.
func (r Runner) Args(req harness.Request) []string {
	args := []string{
		"-p", req.Prompt, "--output-format", "stream-json", "--verbose",
		"--permission-mode", "acceptEdits", "--allowedTools", strings.Join(allowedTools(req.Rights), ","),
		"--max-turns", strconv.Itoa(req.MaxTurns),
	}
	if r.PluginDir != "" {
		args = append(args, "--plugin-dir", r.PluginDir)
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	return args
}

// allowedTools renders neutral rights as Claude Code permission rules.
// Subagents and skills are always allowed: what they do needs a right itself.
func allowedTools(r harness.Rights) []string {
	if len(r.Tools) > 0 {
		return r.Tools
	}
	var out []string
	if r.Read {
		out = append(out, "Read")
	}
	if r.Edit {
		out = append(out, "Write", "Edit", "MultiEdit")
	}
	if r.Read {
		out = append(out, "Glob", "Grep")
	}
	out = append(out, "Agent", "Skill")
	for _, program := range r.Run {
		out = append(out, "Bash("+program+":*)")
	}
	if r.Read {
		out = append(out, "mcp__strata__strata_search", "mcp__strata__strata_show")
	}
	return out
}

// Exec runs headless sessions with bin (default: `claude` from PATH).
func Exec(bin string) ExecFunc {
	if bin == "" {
		bin = "claude"
	}
	return func(ctx context.Context, dir string, args, env []string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // G204: the user's own claude; args built by the runner
		cmd.Dir, cmd.Env = dir, env
		cmd.WaitDelay = 10 * time.Second
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return out, fmt.Errorf("claude: %w: %s", err, excerpt(stderr.String()))
		}
		return out, nil
	}
}

// excerpt joins the first three lines of s.
func excerpt(s string) string {
	const n = 3
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[:min(n, len(lines))], " / ")
}
