package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// Model arrival order explicitly, without timing goroutines against Git.
func TestPreSnapshotBatch(t *testing.T) {
	t.Parallel()
	root := gitFixture(t)
	h := handler{ctx: context.Background(), inst: &config.Instance{Root: root}}
	base := filepath.Join(root, SessionDir, ".pre-bash")
	take := func(seen []byte) []byte {
		t.Helper()
		data, err := h.batchSnapshot(base, seen)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	first := take(nil)
	during := read(base + ".epoch")
	testutil.WriteFile(t, root, "fresh", "new")
	second := take(nil)
	if string(first) != "{}" || string(second) != "{}" {
		t.Fatal("waiter did not reuse walk")
	}
	later := take(during)
	var files map[string]string
	if err := json.Unmarshal(later, &files); err != nil || files["fresh"] == "" {
		t.Fatalf("stale snapshot: %v %v", files, err)
	}
	if string(second) != "{}" {
		t.Fatal("new scan changed an earlier baseline")
	}
	// A leader exited before publishing. A waiting caller must rescan.
	if err := os.Remove(base + ".data"); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, root, "another", "next")
	if err := json.Unmarshal(take(during), &files); err != nil || files["another"] == "" {
		t.Fatal("missing recovery scan")
	}
}

// Force the gap between Git enumerating the tree and the hook receiving
// its result. A second status walk alone cannot close that gap.
func TestBashKeepsAmbiguousWrites(t *testing.T) {
	root := gitFixture(t)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("REAL_GIT", git)
	t.Setenv("TREE", root)
	testutil.WriteFile(t, root, ".git/incoming/old.py", "outside")

	oldPath := os.Getenv("PATH")
	shim := `#!/bin/sh
set -eu
"$REAL_GIT" "$@" > "$TREE/.git/list"
if test -f "$TREE/external.py"; then
    echo changed > "$TREE/post.py"
else
    mv "$TREE/.git/incoming" "$TREE/incoming"
    mkdir "$TREE/dir"
    echo outside > "$TREE/dir/external.py"
    echo outside > "$TREE/external.py"
fi
cat "$TREE/.git/list"
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+oldPath)
	call := bashCall(t, root, "a", "walk", "python gen.py")
	if r := run(t, "pre-bash", call, Env{}); r.code != 0 || r.err != "" {
		t.Fatalf("pre: %+v", r)
	}
	b, err := os.ReadFile(snapPath(root, "a", "walk"))
	if err != nil || string(b) != "{}" || Fingerprint(root, "external.py") == "" || Fingerprint(root, "incoming/old.py") == "" {
		t.Fatalf("missing race: %s %v", b, err)
	}
	testutil.WriteFile(t, root, "incoming/sibling.py", "mine")
	testutil.WriteFile(t, root, "dir/sibling.py", "mine")
	testutil.WriteFile(t, root, "mine.py", "mine")
	testutil.WriteFile(t, root, "post.py", "overwritten during post")
	if r := run(t, "post-bash", call, Env{}); r.code != 0 || r.err != "" {
		t.Fatalf("post: %+v", r)
	}
	st := loadState(root, "a")
	for _, rel := range []string{"incoming/old.py", "dir/external.py", "dir/sibling.py", "external.py", "post.py", "mine.py"} {
		if !st.claimed(rel) {
			t.Errorf("missing %s: %+v", rel, st.Files)
		}
	}
}

func TestPreSnapshotLiveHolder(t *testing.T) {
	t.Parallel()
	root := gitFixture(t)
	lock, err := fsutil.TryLock(filepath.Join(root, SessionDir, ".pre-bash.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Unlock() }()
	// A previous fallback scan also predates the new file.
	testutil.WriteFile(t, root, filepath.Join(SessionDir, ".pre-bash.late.epoch"), "previous")
	testutil.WriteFile(t, root, filepath.Join(SessionDir, ".pre-bash.late.data"), "{}")
	// The leader has advanced the epoch but has yet to publish data.
	testutil.WriteFile(t, root, filepath.Join(SessionDir, ".pre-bash.epoch"), "scanning")
	testutil.WriteFile(t, root, "fresh", "new")
	h := handler{ctx: context.Background(), inst: &config.Instance{Root: root}}
	done := make(chan []byte, 1)
	go func() { b, _ := h.preSnapshot(); done <- b }()
	select {
	case b := <-done:
		var files map[string]string
		if json.Unmarshal(b, &files) != nil || files["fresh"] == "" {
			t.Fatal("fallback missed fresh file")
		}
	case <-time.After(time.Second):
		t.Fatal("waited for live leader")
	}
}

func TestBashDirectoryMoves(t *testing.T) {
	t.Parallel()
	root := gitFixture(t)
	outside := t.TempDir()
	testutil.WriteFile(t, outside, "old/deep/item.py", "pass\n")
	testutil.WriteFile(t, root, "from/nested/another.py", "pass\n")
	call := bashCall(t, root, "move", "rename", "mv scripts new")
	if r := run(t, "pre-bash", call, Env{}); r.code != 0 || r.err != "" {
		t.Fatalf("pre: %+v", r)
	}
	if err := os.Mkdir(filepath.Join(root, "to"), 0o700); err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{
		filepath.Join(root, "from", "nested"): "to/renamed",
		filepath.Join(root, "scripts"):        "new",
		filepath.Join(outside, "old"):         "imported",
	} {
		if err := os.Rename(from, filepath.Join(root, to)); err != nil {
			t.Fatal(err)
		}
	}
	testutil.WriteFile(t, root, "new/sibling.py", "added")
	if r := run(t, "post-bash", call, Env{}); r.code != 0 || r.err != "" {
		t.Fatalf("post: %+v", r)
	}
	owner := loadState(root, "move")
	other := NotYours(root, "other")
	for _, rel := range []string{"to/renamed/another.py", "new/go.mod", "new/testing/find-leaked-fixtures/main.py", "imported/deep/item.py"} {
		c := owner.Files[rel]
		if c.Via != ViaBash || c.FP != Fingerprint(root, rel) || other[rel] != "move" {
			t.Errorf("%s: claim %+v, owner seen by other session %q", rel, c, other[rel])
		}
	}
}

// Git can expose an unchanged file without touching its timestamps.
func TestBashGitVisibility(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		command string
		want    []string
	}{
		{"git add -f hidden.py", []string{"hidden.py"}},
		{"git rm --cached scripts/go.mod", []string{"scripts/go.mod"}},
		{"echo .strata/ > .gitignore", []string{".gitignore", "hidden.py"}},
	} {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()
			root := gitFixture(t)
			testutil.WriteFile(t, root, ".gitignore", ".strata/\nhidden.py\n")
			testutil.WriteFile(t, root, "hidden.py", "pass\n")
			call := bashCall(t, root, "a", "visibility", tc.command)
			if r := run(t, "pre-bash", call, Env{}); r.code != 0 || r.err != "" {
				t.Fatalf("pre: %+v", r)
			}
			cmd := exec.CommandContext(t.Context(), "sh", "-c", tc.command)
			cmd.Dir = root
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if r := run(t, "post-bash", call, Env{}); r.code != 0 || r.err != "" {
				t.Fatalf("post: %+v", r)
			}
			got := loadState(root, "a").Files
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for _, rel := range tc.want {
				if c := got[rel]; c.Via != ViaBash || c.FP != Fingerprint(root, rel) {
					t.Errorf("%s: %+v", rel, c)
				}
			}
		})
	}
}

// Hold the first Git result after enumeration. The next 31 callers need a
// newer walk, but they should not each start a separate Git process.
func TestPreSnapshotSlowLeader(t *testing.T) {
	root := gitFixture(t)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("REAL_GIT", git)
	t.Setenv("TRACE_DIR", dir)
	shim := `#!/bin/sh
set -eu
echo scan >> "$TRACE_DIR/scans"
if mkdir "$TRACE_DIR/first" 2>/dev/null; then
    "$REAL_GIT" "$@" > "$TRACE_DIR/list"
    touch "$TRACE_DIR/ready"
    sleep 0.8
    cat "$TRACE_DIR/list"
else
    exec "$REAL_GIT" "$@"
fi
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	h := handler{ctx: t.Context(), inst: &config.Instance{Root: root}}
	start := time.Now()
	first := make(chan []byte, 1)
	go func() { b, _ := h.preSnapshot(); first <- b }()
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		}
		if time.Since(start) > 3*time.Second {
			t.Fatal("leader did not enumerate files")
		}
		time.Sleep(5 * time.Millisecond)
	}
	testutil.WriteFile(t, root, "fresh", "new")
	const late = 31
	results := make(chan []byte, late)
	for range late {
		go func() { b, _ := h.preSnapshot(); results <- b }()
	}
	for range late {
		var files map[string]string
		if json.Unmarshal(<-results, &files) != nil || files["fresh"] == "" {
			t.Error("late caller missed fresh file")
		}
	}
	elapsed := time.Since(start)
	if string(<-first) != "{}" {
		t.Error("expected original empty baseline")
	}
	scans, err := os.ReadFile(filepath.Join(dir, "scans"))
	if err != nil {
		t.Fatal(err)
	}
	n := bytes.Count(scans, []byte("scan\n"))
	t.Logf("%d scans, late callers finished in %s from leader start", n, elapsed)
	if n != 2 {
		t.Errorf("got %d Git scans, want one leader and one shared follow-up", n)
	}
}
