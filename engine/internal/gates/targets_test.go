package gates

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestFilesTypeChanges(t *testing.T) {
	t.Parallel()
	_, dir := repo(t, map[string]string{"target": "inside", "to-link": "old", "escape": "old"})
	link := func(name, target string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	link("from-link", "target")
	sh(t, dir, "git", "add", "from-link")
	// A gitlink needs only a commit ID, no checkout or remote.
	head, err := git(t.Context(), dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	sh(t, dir, "git", "update-index", "--add", "--cacheinfo", "160000", strings.TrimSpace(head[0]), "from-submodule")
	sh(t, dir, "git", "commit", "-qm", "track link and gitlink")

	for _, name := range []string{"from-link", "to-link", "escape"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	testutil.WriteFile(t, dir, "from-link", "new")
	testutil.WriteFile(t, dir, "from-submodule", "new")
	link("to-link", "target")
	outside := t.TempDir()
	testutil.WriteFile(t, outside, "outside", "external")
	rel, err := filepath.Rel(dir, outside)
	if err != nil {
		t.Fatal(err)
	}
	link("escape", filepath.Join(rel, "outside"))

	check := func(sel Selection, want ...string) {
		t.Helper()
		got, err := Files(t.Context(), dir, sel, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range want {
			if !slices.Contains(got, name) {
				t.Errorf("selection %d missing %s", sel, name)
			}
		}
		if len(got) != len(want) {
			t.Errorf("selection %d: got %v, want %v", sel, got, want)
		}
	}
	// A link that leaves the repository stays listed: the secrets gate is skipped
	// when nothing is selected, so dropping paths can pass a commit unscanned.
	want := []string{"escape", "from-link", "from-submodule", "to-link"}
	check(SelectChanged, want...)
	check(SelectStaged)
	sh(t, dir, "git", "add", "-A")
	check(SelectStaged, want...)
	check(SelectChanged, want...)
}

// Moving a file and leaving an absolute link to it must not empty the selection.
func TestFilesAbsoluteLinkInsideRepo(t *testing.T) {
	t.Parallel()
	_, dir := repo(t, map[string]string{"moved": "old"})
	testutil.WriteFile(t, dir, "copy", "new")
	if err := os.Remove(filepath.Join(dir, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "copy"), filepath.Join(dir, "moved")); err != nil {
		t.Fatal(err)
	}
	sh(t, dir, "git", "add", "moved")
	got, err := Files(t.Context(), dir, SelectStaged, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"moved"}) {
		t.Errorf("got %v, want [moved]", got)
	}
}
