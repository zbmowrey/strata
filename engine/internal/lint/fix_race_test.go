package lint

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestStaleFix(t *testing.T) {
	t.Parallel()
	for _, edit := range []string{"KEEP-EDIT\n", ""} {
		t.Run(edit, func(t *testing.T) {
			dir := t.TempDir()
			const rel = "knowledge/test/note.md"
			testutil.WriteFile(t, dir, rel, "---\nid: note\n---\nbody   \n")
			f := corpus.File{Abs: filepath.Join(dir, rel), Rel: rel, Kind: corpus.Shard}
			items := parseAll([]corpus.File{f})
			if edit == "" {
				if err := os.Remove(f.Abs); err != nil {
					t.Fatal(err)
				}
			} else {
				testutil.WriteFile(t, dir, rel, edit)
			}
			fixed, err := applyFixes(items, &config.Instance{Root: dir}, Options{})
			if err == nil || len(fixed) > 0 {
				t.Fatalf("stale fix %v: %v", fixed, err)
			}
			got, err := os.ReadFile(f.Abs)
			if string(got) != edit || os.IsNotExist(err) != (edit == "") {
				t.Fatalf("edit lost: %q %v", got, err)
			}
		})
	}
}
