package garden

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
)

// DismissedFile remembers plan tasks the owner or the gardener dismissed, so
// they are not planned again (07 §2). Local and gitignored like the
// telemetry it judges; it lives in the main instance, so a dismissal made in
// a garden worktree survives the run. Delete a line to bring a task back.
const DismissedFile = ".strata/garden/dismissed.jsonl"

// Dismissal is one dismissed task.
type Dismissal struct {
	ID     string `json:"id"` // the task id, e.g. scriptify:bash:<normalized_hash>
	At     string `json:"at"` // RFC 3339, UTC
	Reason string `json:"reason,omitempty"`
}

// dismissable lists the task types a dismissal applies to: candidates drawn
// from usage patterns, which no edit to the knowledge base can resolve.
var dismissable = []string{Scriptify}

// Dismiss records that the task id should not be planned again. From a
// garden worktree it writes to the main instance.
func Dismiss(inst *config.Instance, id, reason string, now time.Time) error {
	typ, target, _ := strings.Cut(id, ":")
	if target == "" || !slices.Contains(dismissable, typ) {
		return fail.New(fail.Usage, "pass a task id from the plan, e.g. scriptify:bash:<hash>", "cannot dismiss %q: only %s tasks can be dismissed", id, strings.Join(dismissable, ", "))
	}
	main, err := MainInstance(inst)
	if err != nil {
		return err
	}
	b, err := json.Marshal(Dismissal{ID: id, At: now.UTC().Format(time.RFC3339), Reason: strings.TrimSpace(reason)})
	if err != nil {
		return fmt.Errorf("garden dismiss: %w", err)
	}
	return appendLine(main.Path(filepath.FromSlash(DismissedFile)), b)
}

// Dismissed returns the dismissed task ids of the instance (of its main
// instance, from a garden worktree). A missing file is empty and malformed
// lines are skipped.
func Dismissed(inst *config.Instance) (map[string]bool, error) {
	main, err := MainInstance(inst)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(main.Path(filepath.FromSlash(DismissedFile)))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("garden dismissed: %w", err)
	}
	defer func() { _ = f.Close() }()
	out := map[string]bool{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var d Dismissal
		if json.Unmarshal(sc.Bytes(), &d) == nil && d.ID != "" {
			out[d.ID] = true
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("garden dismissed: %w", err)
	}
	return out, nil
}
