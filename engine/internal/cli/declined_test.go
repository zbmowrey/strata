package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestLinkDeclined: the key takes the first suggested pair off the list of
// `related --suggest` and changes neither search nor the link graph.
func TestLinkDeclined(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	get := func(args ...string) string {
		t.Helper()
		out, errOut, code := run(t, append([]string{"--root", dir, "--format", "jsonl"}, args...)...)
		if code != 0 {
			t.Fatalf("%v: code=%d stderr=%s", args, code, errOut)
		}
		return msRE(out)
	}
	const a, b = "alembic-autogenerate-limits", "migration-rollback"
	queries := [][]string{{"search", "alembic migration locks"}, {"search", a}, {"search", "link declined"}, {"related", a}, {"related", b}}
	var before []string
	for _, q := range queries {
		before = append(before, get(q...))
	}
	first, rest, _ := strings.Cut(get("related", "--suggest", "--limit", "0"), "\n")
	if !strings.Contains(first, `"a":"`+a+`"`) || !strings.Contains(first, `"b":"`+b+`"`) {
		t.Fatalf("fixture: first suggestion is %s", first)
	}
	files, err := filepath.Glob(filepath.Join(dir, "knowledge", "*", "*", a+".md"))
	if err != nil || len(files) != 1 {
		t.Fatalf("fixture: %v %v", files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	out := strings.Replace(string(raw), "\nsources:", "\nlink_declined: ["+b+"]\nsources:", 1)
	if out == string(raw) {
		t.Fatal("fixture: no sources line")
	}
	if err := os.WriteFile(files[0], []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := get("related", "--suggest", "--limit", "0"); got != rest {
		t.Errorf("suggestions:\n%s\nwant\n%s", got, rest)
	}
	for i, q := range queries {
		if got := get(q...); got != before[i] {
			t.Errorf("%v:\n%s\nwant\n%s", q, got, before[i])
		}
	}
}
