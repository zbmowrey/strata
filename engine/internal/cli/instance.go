package cli

import (
	"fmt"
	"os"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/garden"
)

// instance opens the instance selected by --root or discovered from cwd.
func (a *app) instance() (*config.Instance, error) { return a.open(config.Open) }

func (a *app) open(how func(root, cwd string) (*config.Instance, error)) (*config.Instance, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("working directory: %w", err)
	}
	inst, err := how(a.g.root, cwd)
	if err != nil {
		return nil, err
	}
	for _, w := range inst.Warnings {
		// A removed setting is said without --verbose too: it did something once.
		removed := w == config.FederationRemoved
		if removed && a.saidRemoved || !removed && !a.g.verbose {
			continue
		}
		a.saidRemoved = a.saidRemoved || removed
		a.warnf("%s", w)
	}
	// Any command run in a garden worktree is progress for its run. A stale
	// fence is reported to writers by garden.CheckFence, not here.
	// Notes of another format get none: nothing may be written there.
	if inst.FormatErr == nil {
		if err := garden.Heartbeat(inst, a.now()); err != nil && a.g.verbose {
			a.warnf("garden heartbeat: %v", err)
		}
	}
	return inst, nil
}

// warnFormat names a format mismatch on stderr, for commands that answer
// without the notes (version, help). Outside an instance it says nothing.
func (a *app) warnFormat() {
	inst, err := a.open(config.OpenAnyFormat)
	if err == nil {
		err = inst.FormatErr
	}
	if fail.CodeOf(err) == fail.Format {
		_, _ = a.io.Err.Write([]byte(sprintf("strata: %v (hint: %s)\n", err, fail.HintOf(err))))
	}
}

// warnf prints a non-essential warning to stderr unless --quiet.
func (a *app) warnf(format string, args ...any) {
	if a.g.quiet {
		return
	}
	_, _ = a.io.Err.Write([]byte("strata: warning: " + sprintf(format, args...) + "\n"))
}
