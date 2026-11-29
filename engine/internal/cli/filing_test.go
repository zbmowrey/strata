package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func golden(t *testing.T, name, got string) {
	t.Helper()
	testutil.Golden(t, filepath.Join("testdata", "golden", name+".golden"), []byte(got))
}

// TestCaptureOutput: the item path stays the first line (and the json
// "path"); the related shards and the filing reminder follow (docs/spec/14 §3).
func TestCaptureOutput(t *testing.T) { //nolint:paralleltest // sets STRATA_NOW
	t.Setenv(NowEnv, "2026-11-07T12:00:00Z")
	dir := testutil.CopyFixture(t, "instance-basic")
	out, _, code := run(t, "--root", dir, "capture", "pytest fixtures leak database connections unless torn down", "--type", "gotcha")
	if code != 0 || !strings.HasPrefix(out, "knowledge/_inbox/20261107-120000-pytest-fixtures-leak-database-connections.md\n") {
		t.Fatalf("capture: %d %q", code, out)
	}
	golden(t, "capture", out)
	out, _, code = run(t, "--root", dir, "--format", "json", "capture", "pgbouncer transaction mode breaks prepared statements")
	if code != 0 {
		t.Fatalf("capture json: %d %q", code, out)
	}
	golden(t, "capture-json", out)
	// Nothing searchable in the text: no related shards, still the reminder.
	if out, _, code = run(t, "--root", dir, "capture", "a b"); code != 0 || strings.Contains(out, "related:") || !strings.Contains(out, "file before you stop: strata file knowledge/_inbox/") {
		t.Fatalf("no terms: %d %q", code, out)
	}
	if _, _, code = run(t, "--root", dir, "--format", "table", "capture", "x"); code != fail.Usage {
		t.Fatalf("bad format: %d", code)
	}
}

func TestNewShardDuplicateCLI(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	args := []string{"--root", dir, "new", "shard", "database/postgres/pool-of-twenty", "--type", "fact", "--title", "The app uses a pool of 20 connection"}
	out, errOut, code := run(t, args...)
	if code != fail.Blocking || out != "" {
		t.Fatalf("blocked: %d %q", code, out)
	}
	golden(t, "new-shard-duplicate", errOut)
	out, errOut, code = run(t, append(args, "--force")...)
	if code != 0 || out != "knowledge/database/postgres/pool-of-twenty.md\n" || !strings.Contains(errOut, "warning: likely duplicate: postgres-connection-pool") {
		t.Fatalf("force: %d %q %q", code, out, errOut)
	}
	args[4] = "database/postgres/pool-of-twenty-2"
	if out, _, code = run(t, append(args, "--distinct-from", "postgres-connection-pool,pool-of-twenty")...); code != 0 {
		t.Fatalf("distinct-from: %d %q", code, out)
	}
}

// TestFileCommand drives every outcome through the CLI: line and json
// output, the own-work requirement of --into, and usage errors.
func TestFileCommand(t *testing.T) { //nolint:paralleltest // sets STRATA_SESSION and STRATA_NOW
	t.Setenv(NowEnv, "2026-11-07T12:00:00Z")
	t.Setenv("STRATA_SESSION", "fs")
	dir := testutil.CopyFixture(t, "instance-basic")
	const (
		retry = "knowledge/_inbox/20261101-120000-retry-budget.md"
		helm  = "knowledge/_inbox/20261102-093000-helm-diff.md"
	)
	// --into a shard the session did not edit: refused, item kept.
	testutil.WriteFile(t, dir, ".strata/session/fs.json", `{"started":"2026-11-07T11:00:00Z"}`)
	if _, errOut, code := run(t, "--root", dir, "file", retry, "--into", "http-timeouts"); code != fail.Usage || !strings.Contains(errOut, "--note-only") {
		t.Fatalf("not own work: %d %q", code, errOut)
	}
	testutil.WriteFile(t, dir, ".strata/session/fs.json", `{"started":"2026-11-07T11:00:00Z","knowledge":["knowledge/api/http/http-timeouts.md"]}`)
	out, errOut, code := run(t, "--root", dir, "--format", "json", "file", retry, "--into", "http-timeouts")
	if code != 0 {
		t.Fatalf("into: %d %q %q", code, out, errOut)
	}
	golden(t, "file-into-json", out)
	out, errOut, code = run(t, "--root", dir, "file", helm, "--new", "infra/k8s/helm-diff-before-upgrade", "--title", "Run helm diff before every upgrade", "--summary", "helm diff shows the rendered change.")
	if code != 0 {
		t.Fatalf("new: %d %q %q", code, out, errOut)
	}
	golden(t, "file-new", out)
	testutil.WriteFile(t, dir, retry, "---\ntype: fact\ncaptured: 2026-11-07T11:00:00Z\nsession: fs\nproject: _adhoc\nsources: []\n---\nA later capture.\n")
	if out, _, code = run(t, "--root", dir, "file", retry, "--defer", "needs the owner"); code != 0 || out != retry+"\n" {
		t.Fatalf("defer: %d %q", code, out)
	}
	if out, _, code = run(t, "--root", dir, "file", retry, "--drop", "not worth keeping"); code != 0 || out != retry+"\n" {
		t.Fatalf("drop: %d %q", code, out)
	}
	for _, args := range [][]string{
		{"file", retry, "--defer", ""},
		{"file", "knowledge/_inbox/nope.md"},
		{"file", "../outside.md", "--drop", "x"},
		{"--format", "table", "file", retry, "--drop", "x"},
	} {
		if _, _, code := run(t, append([]string{"--root", dir}, args...)...); code != fail.Usage {
			t.Errorf("%v: code %d", args, code)
		}
	}
}
