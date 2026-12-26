package garden

import (
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/srcref"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestSourceDriftDirectory: a hash is only ever recorded for a file, so a folder
// at that path replaced it, and the plan says so.
func TestSourceDriftDirectory(t *testing.T) {
	t.Parallel()
	root := testutil.CopyFixture(t, "instance-basic")
	k := "knowledge/infra/drift/"
	h := srcref.HashBytes([]byte("one file\n"))
	testutil.WriteFile(t, root, "docs/split.md/part.md", "part\n")
	testutil.WriteFile(t, root, "docs/a.txt", "a\n")
	testutil.WriteFile(t, root, k+"split.md", hashShardDoc("split", [3]string{"docs/split.md", "2026-10-15", h}))
	testutil.WriteFile(t, root, k+"split-set.md", hashShardDoc("split-set", [3]string{"docs/{a.txt,split.md}", "2026-10-15", h}))

	inst, err := config.Open(root, "")
	if err != nil {
		t.Fatal(err)
	}
	got := driftTasks(t, inst)
	for id, ref := range map[string]string{"split": "docs/split.md", "split-set": "docs/{a.txt,split.md}"} {
		tk, ok := got[id]
		if !ok {
			t.Errorf("%s: not in the plan", id)
			continue
		}
		if s := driftSrc(t, tk); s["via"] != "directory" || s["ref"] != ref || s["at"] != "2026-10-15" {
			t.Errorf("%s: %v", id, s)
		}
		if un, _ := tk.Evidence["unresolved"].([]string); slices.Contains(un, ref) {
			t.Errorf("%s: also listed as unresolved", id)
		}
		if !strings.Contains(tk.SuggestedAction, "folder") {
			t.Errorf("%s: action does not name the folder: %s", id, tk.SuggestedAction)
		}
	}
}
