package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/lint"
	"github.com/zbmowrey/strata/engine/internal/telemetry"
)

// Events are the supported hook events (`strata hook <event>`).
var Events = []string{sessionStart, preEdit, "post-edit", "pre-bash", "post-bash", stop, "pre-compact"}

// GateResult is the outcome of running a gate stage.
type GateResult struct {
	ScanNotes []string
	Report    string // formatted findings (docs/spec/06 §3), empty when clean
	Hash      string // stable hash of the blocking finding set
	Rules     map[string]int
	Blocked   []Blocked // the blocking findings, for the lapse record
	Blocking  int
	// NotYours are the findings that would block but sit in files another
	// session changed last (GateRequest.NotYours): advisory here.
	NotYours []Blocked
}

// Blocked is one blocking finding: its gate, rule and file, and for a
// not-yours finding the session that changed the file.
type Blocked struct {
	Gate, Rule, File, Session string
}

// GateRequest is one gate-stage run a hook asks for.
type GateRequest struct {
	Stage string
	Paths []string   // nil = the stage's default targets (changed files for stop)
	Scope lint.Scope // own work for strata-lint's write-time rules (docs/spec/14 §2)
	// NotYours maps files another session changed last to its id; their
	// blocking findings become advisory (stop stage, docs/spec/06 §2.3).
	NotYours map[string]string
	// CanBlock is false once the loop guard lets the stop through whatever
	// the known findings are (docs/spec/06 §2.1).
	CanBlock bool
}

// Gates runs a gate stage. Wired by the CLI to internal/gates.
type Gates func(ctx context.Context, inst *config.Instance, req GateRequest) (GateResult, error)

// GardenAuto runs the deterministic gardener's safe subset at session start
// for the paths the index refresh found changed.
type GardenAuto func(ctx context.Context, inst *config.Instance, changed []string) (string, error)

// GardenLine takes the session-start garden decision (report a run, resume
// a lost one, launch on due debt) and returns its line ("" for none).
type GardenLine func(ctx context.Context, inst *config.Instance, now time.Time) (string, error)

// Env is everything a hook needs besides its payload.
type Env struct {
	Now        func() time.Time
	Out        io.Writer
	Err        io.Writer
	Gates      Gates
	GardenAuto GardenAuto
	GardenLine GardenLine
	Root       string // instance root override (--root); else discovered from the payload cwd
	Subagent   bool
}

// outcome is what a handler decided.
type outcome struct {
	stdout string
	stderr string
	label  string // telemetry outcome
	code   int
}

// Run executes one hook and returns the process exit code. Internal errors
// never block: they exit 0 with a one-line warning on stderr.
func Run(ctx context.Context, event string, stdin io.Reader, env Env) (code int) {
	start := time.Now()
	if env.Now == nil {
		env.Now = time.Now
	}
	defer func() {
		if r := recover(); r != nil {
			_, _ = fmt.Fprintf(env.Err, "strata hook %s: internal error: %v (fail-open)\n", event, r)
			code = 0
		}
	}()
	in, err := Decode(stdin)
	if err != nil {
		return warn(env, event, err)
	}
	inst, err := instanceFor(in, env)
	if err == nil && inst.FormatErr != nil {
		h := &handler{ctx: ctx, in: in, inst: inst, env: env, tel: telemetry.New(inst, env.Now)}
		return h.otherFormat(event)
	}
	if err != nil {
		if fail.CodeOf(err) == fail.Format {
			return formatNotice(env, event, err)
		}
		if fail.CodeOf(err) == fail.NotInstance {
			return 0 // hooks outside an instance are a no-op
		}
		return warn(env, event, err)
	}
	h := &handler{ctx: ctx, in: in, inst: inst, env: env, tel: telemetry.New(inst, env.Now).WithSession(in.SessionID)}
	out, err := h.dispatch(event)
	if err != nil {
		return warn(env, event, err)
	}
	if out.stdout != "" {
		_, _ = io.WriteString(env.Out, out.stdout)
	}
	if out.stderr != "" {
		_, _ = io.WriteString(env.Err, out.stderr)
	}
	_ = h.tel.Emit("hook", map[string]any{"hook": event, "ms": time.Since(start).Milliseconds(), "outcome": out.label})
	return out.code
}

func warn(env Env, event string, err error) int {
	_, _ = fmt.Fprintf(env.Err, "strata hook %s: %v (fail-open)\n", event, err)
	return 0
}

func instanceFor(in *Input, env Env) (*config.Instance, error) {
	if env.Root != "" {
		return config.OpenAnyFormat(env.Root, "")
	}
	cwd := in.CWD
	if cwd == "" {
		return nil, fail.New(fail.NotInstance, "", "hook payload has no cwd")
	}
	return config.OpenAnyFormat("", cwd)
}

type handler struct {
	ctx  context.Context
	in   *Input
	inst *config.Instance
	tel  *telemetry.Writer
	env  Env
}

func (h *handler) dispatch(event string) (outcome, error) {
	switch event {
	case sessionStart:
		return h.sessionStart()
	case preEdit:
		return h.preEdit()
	case "post-edit":
		return h.postEdit()
	case "pre-bash":
		return h.preBash()
	case "post-bash":
		return h.postBash()
	case stop:
		return h.stop()
	case "pre-compact":
		return h.preCompact()
	default:
		return outcome{}, fail.New(fail.Usage, "events: "+strings.Join(Events, ", "), "unknown hook event %q", event)
	}
}

// rel converts an absolute path to an instance-relative slash path; ok is
// false for paths outside the instance. Symlinked roots (macOS /var →
// /private/var) are resolved on both sides.
func (h *handler) rel(abs string) (string, bool) {
	if abs == "" {
		return "", false
	}
	if r, ok := within(h.inst.Root, abs); ok {
		return r, true
	}
	root, err := filepath.EvalSymlinks(h.inst.Root)
	if err != nil {
		return "", false
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", false
	}
	return within(root, filepath.Join(dir, filepath.Base(abs)))
}

func within(base, p string) (string, bool) {
	r, err := filepath.Rel(base, p)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", false
	}
	r = filepath.ToSlash(r)
	// Nested worktrees (agent forks, garden runs) are separate checkouts:
	// this instance's guards and gates do not apply to them.
	for _, wt := range []string{".claude/worktrees/", ".strata/worktrees/"} {
		if strings.HasPrefix(r, wt) {
			return "", false
		}
	}
	return r, true
}

// blockJSON renders a Stop-style block decision.
func blockJSON(reason string) string {
	b, _ := json.Marshal(map[string]string{"decision": "block", "reason": reason})
	return string(b) + "\n"
}

// systemMessage renders a message shown to the user (not the model).
func systemMessage(msg string) string {
	b, _ := json.Marshal(map[string]any{"systemMessage": msg})
	return string(b) + "\n"
}

// additionalContext renders context added for the model on events that
// support it (PreToolUse, PostToolUse, SessionStart).
func additionalContext(event, text string) string {
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": event, "additionalContext": text}})
	return string(b) + "\n"
}
