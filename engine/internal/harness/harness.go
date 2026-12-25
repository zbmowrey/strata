// Package harness is the seam between the engine and the coding agent it
// drives: the port says what is asked of an agent in neutral terms, and each
// agent has one implementation in a package of its own (claudecode).
package harness

import (
	"context"

	"github.com/zbmowrey/strata/engine/internal/setup"
)

// Runner runs prompts with one coding agent.
type Runner interface {
	// Setup makes dir a Strata instance wired the way this agent needs it
	// (instruction file, hooks, permissions).
	Setup(ctx context.Context, dir string, opt setup.Options) error
	// Run runs one headless session and reports what it did. The trace is
	// never nil: a session that fails returns what is known of it along with
	// the error. The time limit is ctx's.
	Run(ctx context.Context, req Request) (*Trace, error)
}

// Request is one session: run this prompt in this folder.
type Request struct {
	Dir      string
	Prompt   string
	Model    string   // empty: the agent's default
	Env      []string // the session's whole environment
	Rights   Rights
	MaxTurns int
}

// Rights is what a session may do without asking.
type Rights struct {
	Run   []string // programs whose commands may run in the shell, with any arguments
	Tools []string // when set, exactly these tools (`Name` or `Bash(program:*)`) in place of the other fields
	Read  bool     // read and search files, and ask the knowledge base
	Edit  bool     // create and change files
}

// Call is one tool use in a session (main loop or subagent). Name and Input
// are neutral; an implementation maps its agent's tools to them:
//
//	Bash                    command
//	Read, Write, Edit       file_path
//	Grep, Glob              pattern
//	strata_search           query
//
// A tool without a neutral name keeps its own name and input.
type Call struct {
	Input  map[string]any
	Name   string
	Native string // the agent's own name for the tool, when it differs from Name
	Sub    bool   // issued by a subagent
}

// Trace is what a session did.
type Trace struct {
	Model   string
	Answer  string
	Result  string // how it ended: success, or error_… (error_max_turns, …)
	Calls   []Call
	CostUSD float64
	Turns   int
	IsError bool
}
