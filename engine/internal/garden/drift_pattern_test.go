package garden

import (
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/srcref"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestSourceDriftPatterns: a glob or brace-list source is judged as the set
// of files it names, by date and by hash, and one that names nothing is
// listed as unresolved and never flagged.
func TestSourceDriftPatterns(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	gitOn(t, repo, "2026-10-01", "init", "--quiet", "-b", "main")
	testutil.WriteFile(t, repo, "infra/a/values.yaml", "a: 1\n")
	testutil.WriteFile(t, repo, "infra/b/values.yaml", "b: 1\n")
	testutil.WriteFile(t, repo, "docs/m.md", "---\ntags: [x]\n---\nbody\n")
	testutil.WriteFile(t, repo, "docs/n.md", "n\n")
	gitOn(t, repo, "2026-10-01", "add", "-A")
	gitOn(t, repo, "2026-10-01", "commit", "--quiet", "-m", "v1")
	testutil.WriteFile(t, repo, "infra/b/values.yaml", "b: 2\n")
	testutil.WriteFile(t, repo, "docs/m.md", "---\ntags: [y]\n---\nbody\n")
	gitOn(t, repo, "2026-11-03", "commit", "--quiet", "-am", "v2")

	inst, err := config.Open(testutil.CopyFixture(t, "instance-basic"), "")
	if err != nil {
		t.Fatal(err)
	}
	k := "knowledge/infra/drift/"
	glob, brace := repo+"/infra/*/values.yaml", repo+" main:infra/{a,b}/values.yaml"
	put := func(id string, refs ...[2]string) {
		testutil.WriteFile(t, inst.Root, k+id+".md", driftShardDoc(id, refs...))
	}
	put("pat-glob", [2]string{glob + " (KEY)", "2026-10-15"})
	put("pat-brace", [2]string{brace, "2026-10-15"})
	put("pat-current", [2]string{glob, "2026-11-03"}, [2]string{brace, "2026-11-03"})
	put("pat-frontmatter", [2]string{repo + "/docs/{m,n}.md", "2026-10-15"})
	put("pat-missing", [2]string{repo + "/docs/{n,gone}.md", "2026-11-03"})
	put("pat-unresolved", [2]string{repo + "/docs/*.nope", "2026-10-15"}, [2]string{glob, "2026-10-15"})
	old := srcref.HashBytes([]byte("old"))
	testutil.WriteFile(t, inst.Root, k+"pat-hash.md", hashShardDoc("pat-hash", [3]string{glob, "2026-11-03", old}))

	got := driftTasks(t, inst)
	for _, id := range []string{"pat-glob", "pat-brace"} {
		s := driftSrc(t, got[id])
		changed, _ := s["changed"].([]string)
		if s["via"] != viaGit || s["last_change"] != "2026-11-03" || s["files"] != 2 || len(changed) != 1 || !strings.HasSuffix(changed[0], "infra/b/values.yaml") {
			t.Errorf("%s: %v", id, s)
		}
	}
	for _, id := range []string{"pat-current", "pat-frontmatter"} {
		if tk, ok := got[id]; ok {
			t.Errorf("%s should not drift: %v", id, tk.Evidence)
		}
	}
	if s := driftSrc(t, got["pat-missing"]); s["via"] != viaMissing {
		t.Errorf("a listed file that is gone: %v", s)
	}
	if u, _ := got["pat-unresolved"].Evidence["unresolved"].([]string); !slices.Equal(u, []string{repo + "/docs/*.nope"}) {
		t.Errorf("unresolved = %v", u)
	}
	s := driftSrc(t, got["pat-hash"])
	cur, _ := s["current"].(string)
	if s["via"] != viaHash || !srcref.ValidHash(cur) {
		t.Fatalf("pat-hash: %v", s)
	}
	testutil.WriteFile(t, inst.Root, k+"pat-hash.md", hashShardDoc("pat-hash", [3]string{glob, "2026-11-03", cur}))
	if tk, ok := driftTasks(t, inst)["pat-hash"]; ok {
		t.Errorf("the current hash still drifts: %v", tk.Evidence)
	}
}
