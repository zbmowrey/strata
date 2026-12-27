package cli

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/hooks"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// refused gives, for every command that uses the notes, arguments that get
// it past the usage checks.
var refused = map[string]string{
	"archive": "a", "bench protocol": "", "bench retrieval": "", "capture": "text", "check": "--all", "context": "a.go",
	"embed index": "", "embed status": "", "file": "x --drop why", "flag": "a stale why",
	"garden": "", "garden abort": "", "garden dismiss": "T1 --reason why", "garden finish": "", "garden launch": "",
	"garden resume": "", "garden start": "", "garden status": "", "garden supervise": "", "garden task": "done T1",
	"gates baseline": "go-lint", "gates explain": "go-lint", "gates list": "", "gitignore sync": "", "hubs": "", "init": "",
	"lint": "", "map": "", "modules": "", "modules list": "", "modules register": "pool ../pool", "modules exports": "", "modules status": "", "modules sync": "", "mv": "a b",
	"new playbook": "p", "new script": "infra/x", "new shard": "infra/x/y --title t --summary s --type fact",
	"perms sync": "", "project activate": "p", "project close": "p", "project handoff": "p", "project list": "",
	"project log": "p --note n", "project new": "p title", "project pause": "p", "project resume": "p", "project show": "p",
	"project track": "p g", "questions answer": "q --owner", "questions apply": "q", "questions ask": "why", "questions list": "",
	"questions show": "q", "related": "a", "resume": "", "run": "x", "scripts build": "--all", "scripts catalog": "",
	"scripts install": "x --candidate d --sha256 h", "scripts list": "", "scripts rollback": "x", "search": "word", "show": "a",
	"sources stamp": "", "status": "", "supersede": "a b", "telemetry prune": "", "telemetry split": "", "telemetry stats": "",
	"telemetry trail": "", "upgrade": "",
}

// notRefused lists the commands that never use the notes of the instance
// they run in, or that report the mismatch themselves (tested below).
var notRefused = map[string]string{
	"bench perf": "generates its own corpora", "doctor": "reports", "embed install": "the user's model directory",
	"embed remove": "the user's model directory", "hook": "reports", "version": "reports",
}

func commandPaths(c *cobra.Command) []string {
	var out []string
	if c.Runnable() {
		out = append(out, strings.TrimPrefix(c.CommandPath(), "strata "))
	}
	for _, sub := range c.Commands() {
		out = append(out, commandPaths(sub)...)
	}
	return out
}

func hashTree(t *testing.T, root string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		var b []byte
		if d.Type().IsRegular() {
			if b, err = os.ReadFile(p); err != nil {
				return err
			}
		}
		_, err = fmt.Fprintf(h, "%s %s %x\n", p, d.Type(), sha256.Sum256(b))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func formatFixture(t *testing.T, format string) string {
	t.Helper()
	root := testutil.CopyFixture(t, "instance-basic")
	testutil.WriteFile(t, root, ".strata/format", format)
	return root
}

// The commands come from the program itself: a new one must be entered in
// one of the two tables, and is refused unless it is in the second.
func TestEveryCommandRefusesOtherFormats(t *testing.T) {
	t.Parallel()
	paths := commandPaths((&app{io: OSStreams()}).rootCmd())
	if len(paths) != len(refused)+len(notRefused) {
		t.Errorf("%d commands, %d in the tables", len(paths), len(refused)+len(notRefused))
	}
	for name, tc := range map[string]struct{ content, want string }{
		"newer":   {"2\n", "knows only up to format 1: a newer release is needed"},
		"damaged": {"two\n", ".strata/format is damaged"},
		"empty":   {"", ".strata/format is damaged"},
	} {
		root := formatFixture(t, tc.content)
		before := hashTree(t, root)
		for _, p := range paths {
			if notRefused[p] != "" {
				continue
			}
			args, ok := refused[p]
			if !ok {
				t.Errorf("command %q is in neither table: does it stop at a newer note format?", p)
				continue
			}
			argv := append([]string{"--root", root}, strings.Fields(p+" "+args)...)
			_, stderr, code := run(t, argv...)
			if code != fail.Format || !strings.Contains(stderr, tc.want) {
				t.Errorf("%s: strata %s %s: exit %d, stderr %q", name, p, args, code, stderr)
			}
			if hashTree(t, root) != before {
				t.Fatalf("%s: strata %s %s changed the instance", name, p, args)
			}
		}
	}
}

func TestReportsNameTheFormat(t *testing.T) {
	t.Parallel()
	root := formatFixture(t, "2\n")
	before := hashTree(t, root)
	for args, want := range map[string]int{
		"version": fail.OK, "version --format json": fail.OK, "help": fail.OK, "search --help": fail.OK,
		"doctor": fail.Blocking, "doctor --fix": fail.Blocking, "doctor --format json": fail.Blocking,
	} {
		stdout, stderr, code := run(t, append([]string{"--root", root}, strings.Fields(args)...)...)
		if code != want || stdout == "" || !strings.Contains(stdout+stderr, "format 2") {
			t.Errorf("strata %s: exit %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}
	for _, event := range hooks.Events {
		if _, _, code := run(t, "--root", root, "hook", event); code != fail.OK { // no payload on stdin
			t.Errorf("hook %s: exit %d", event, code)
		}
	}
	if hashTree(t, root) != before {
		t.Error("a report changed the instance")
	}
}
