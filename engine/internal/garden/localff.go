package garden

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
)

// LocalMergeFF is the [garden] local_merge value that fast-forwards the
// default branch at a local finish (D-039).
const LocalMergeFF = "ff"

// errNoFF marks a fast-forward that was refused; the caller keeps the branch.
var errNoFF = errors.New("fast-forward refused")

// fastForward moves the default branch to the garden branch in a repository
// without an origin remote (docs/spec/14 §6, D-039). It acts only when the
// default branch still points at the run's base, so the move is a pure
// fast-forward that keeps the gardener's commits separate (revertable).
// Where the default branch is checked out in the main tree, `git merge
// --ff-only` runs there: git aborts rather than overwrite local changes.
// Where it is checked out in another worktree, nothing moves. Otherwise the
// ref is updated atomically against its expected value. Nothing is forced.
// On success the branch is deleted and the outcome is local-ff; a refusal
// returns an error wrapping errNoFF.
func fastForward(ctx context.Context, inst *config.Instance, s *Session, digest string) (*FinishResult, error) {
	ref := "refs/heads/" + s.Base
	tip, err := git(ctx, inst.Root, "rev-parse", "--verify", ref)
	if err != nil {
		return nil, fmt.Errorf("%w: default branch %s not found", errNoFF, s.Base)
	}
	head, err := git(ctx, inst.Root, "rev-parse", "--verify", s.Branch)
	if err != nil {
		return nil, err
	}
	base := s.BaseSHA
	if base == "" { // a lease written before base_sha existed
		if base, err = git(ctx, inst.Root, "merge-base", ref, s.Branch); err != nil {
			return nil, fmt.Errorf("%w: no common base", errNoFF)
		}
	}
	if tip != base {
		return nil, fmt.Errorf("%w: %s moved since the run started", errNoFF, s.Base)
	}
	if err := moveBranch(ctx, inst, s, ref, base, head); err != nil {
		return nil, err
	}
	if _, err := git(ctx, inst.Root, "worktree", "remove", "--force", s.Worktree); err != nil {
		return nil, err
	}
	// The branch is merged into the default branch (which now points at
	// head); delete it only if it still points there.
	if _, err := git(ctx, inst.Root, "update-ref", "-d", "refs/heads/"+s.Branch, head); err != nil {
		return nil, err
	}
	record(inst.Root, s, OutcomeLocalFF, time.Now(), nil)
	res := &FinishResult{V: 1, Digest: digest, Merged: s.Base, Message: fmt.Sprintf(
		"no origin remote: fast-forwarded %s to %s (digest: %s); undo with `git revert %s..%s`",
		s.Base, short(head), digest, short(base), short(head))}
	return res, cleanup(ctx, inst, s, false)
}

// moveBranch fast-forwards ref from base to head by the safest method its
// checkout allows.
func moveBranch(ctx context.Context, inst *config.Instance, s *Session, ref, base, head string) error {
	where, err := checkedOutAt(ctx, inst.Root, ref)
	if err != nil {
		return err
	}
	main, err := git(ctx, inst.Root, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	switch {
	case where == "":
		if _, err := git(ctx, inst.Root, "update-ref", "-m", "garden: fast-forward "+s.Branch, ref, head, base); err != nil {
			return fmt.Errorf("%w: %w", errNoFF, err)
		}
	case sameDir(where, main):
		if _, err := git(ctx, inst.Root, "merge", "--ff-only", "--quiet", s.Branch); err != nil {
			return fmt.Errorf("%w: git merge --ff-only in the working tree failed (local changes?): %w", errNoFF, err)
		}
	default:
		return fmt.Errorf("%w: %s is checked out in another worktree (%s)", errNoFF, s.Base, where)
	}
	return nil
}

// checkedOutAt returns the worktree that has ref checked out ("" if none).
func checkedOutAt(ctx context.Context, root, ref string) (string, error) {
	out, err := git(ctx, root, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	dir := ""
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			dir = strings.TrimPrefix(line, "worktree ")
		case line == "branch "+ref:
			return dir, nil
		}
	}
	return "", nil
}

func short(sha string) string { return sha[:min(len(sha), 12)] }

// sameDir compares two directories after resolving symlinks (macOS temp
// dirs live under a /var → /private/var link).
func sameDir(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}
