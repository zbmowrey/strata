package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestQuestionsAnswerOwner(t *testing.T) {
	const id = "q-20261103-coverage-floor"
	for _, k := range []string{"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_SESSION_ID", "CODEX_THREAD_ID", "CODEX_SANDBOX"} {
		t.Setenv(k, "")
	}
	cases := []struct {
		name, typed, env string
		tty              bool
		code             int
		want             []string
		written          string
	}{
		{"keeps written text", "ok\nyes\n", "", true, 0, []string{"## Answer\nLine one.\nLine two.\n\nok\n"}, "Line one.\nLine two.\n"},
		{"yes", "Go with 80.\nyes\n", "", true, 0, []string{"status: answered", "answered_by: owner", "allows_edit: true", "## Answer\nGo with 80.\n"}, ""},
		{"no leave", "Leave it.\nno\n", "", true, 0, []string{"answered_by: owner", "allows_edit: false"}, ""},
		{"empty answer", "\nyes\n", "", true, fail.Usage, []string{"status: open"}, ""},
		{"cut short", "Go", "", true, fail.Usage, []string{"status: open"}, ""},
		{"no terminal", "x\nyes\n", "", false, fail.Usage, []string{"status: open"}, ""},
		{"agent session", "x\nyes\n", "CLAUDECODE", true, fail.Usage, []string{"status: open"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.env != "" {
				t.Setenv(c.env, "1")
			}
			dir := testutil.CopyFixture(t, "instance-basic")
			q := filepath.Join(dir, "knowledge", "_questions", id+".md")
			if c.written != "" {
				raw, err := os.ReadFile(q)
				if err != nil {
					t.Fatal(err)
				}
				testutil.WriteFile(t, filepath.Dir(q), filepath.Base(q), strings.Replace(string(raw), "## Answer\n", "## Answer\n"+c.written, 1))
			}
			var out, errb bytes.Buffer
			code := Main([]string{"--root", dir, "questions", "answer", id, "--owner"},
				Streams{In: strings.NewReader(c.typed), Out: &out, Err: &errb, InTTY: c.tty, OutTTY: c.tty})
			raw, err := os.ReadFile(q)
			if err != nil {
				t.Fatal(err)
			}
			if code != c.code {
				t.Fatalf("code %d stderr %q", code, errb.String())
			}
			for _, w := range c.want {
				if !strings.Contains(string(raw), w) {
					t.Errorf("missing %q in:\n%s", w, raw)
				}
			}
			if _, lint, code := run(t, "--root", dir, "lint", "knowledge/_questions"); code != 0 {
				t.Errorf("lint: code %d %s", code, lint)
			}
		})
	}
}
