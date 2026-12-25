package gates

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// ratchetRepo is an instance whose "types" gate reports each line holding BAD,
// except while a file named degraded exists: then it reports nothing, as a
// type checker does when its environment is incomplete. The baseline holds the
// one finding of a/x.txt and the one of b/x.txt.
func ratchetRepo(t *testing.T, module string) (r *Runner, dir string, entries func() int) {
	t.Helper()
	inst, dir := repo(t, map[string]string{"a/x.txt": "BAD a\n", "a/mod": "", "b/x.txt": "BAD b\n", "b/mod": ""})
	degraded := filepath.Join(dir, "ignored.txt")
	bin := tool(t, "types", "[ -e '"+degraded+"' ] && exit 0\ngrep -Hn BAD \"$@\"\nexit 0")
	cfg := cfgOf(t, `
[[gate]]
id = "types"
applies_to = ["**/x.txt"]
cmd = ["`+bin+`", "{targets}"]
parser = "lines"
lines_regex = '^(?P<file>[^:]+):(?P<line>\d+):(?P<message>.*)$'
baseline = ".strata/baselines/types.json"
stages = ["stop", "commit", "ci"]
`+module)
	if n, err := AcceptBaseline(context.Background(), inst, cfg, "types", true); err != nil || n != 2 {
		t.Fatalf("accept: %d %v", n, err)
	}
	return &Runner{Inst: inst, Cfg: cfg, Ratchet: true}, dir, func() int {
		t.Helper()
		b, err := LoadBaseline(filepath.Join(dir, ".strata", "baselines", "types.json"), "types")
		if err != nil {
			t.Fatal(err)
		}
		return len(b.Entries)
	}
}

func runTypes(t *testing.T, r *Runner, stage string, files ...string) GateResult {
	t.Helper()
	rep, err := r.Run(context.Background(), Request{Stage: stage, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	return rep.Gates[0]
}

// A commit-stage run never rewrites an external tool's baseline, whatever the
// tool reports. (TestStrataLintBaseline covers the built-in gates.)
func TestCommitNeverShrinksBaseline(t *testing.T) {
	t.Parallel()
	r, dir, entries := ratchetRepo(t, "")
	testutil.WriteFile(t, dir, "ignored.txt", "")
	if res := runTypes(t, r, StageCommit, "a/x.txt"); res.Status != StatusPass {
		t.Fatalf("live run: %+v", res)
	}
	if n := entries(); n != 2 {
		t.Fatalf("the commit left %d of 2 baseline entries", n)
	}
}

// A result cached while the tool was degraded says nothing about the findings
// that exist now, so replaying it at any stage keeps the baseline.
func TestCachedResultNeverShrinksBaseline(t *testing.T) {
	t.Parallel()
	r, dir, entries := ratchetRepo(t, "")
	testutil.WriteFile(t, dir, "ignored.txt", "")
	r.Ratchet = false // a hook run: it caches the result and leaves the baseline
	runTypes(t, r, StageStop, "a/x.txt")
	sh(t, dir, "rm", "ignored.txt")
	r.Ratchet = true
	for _, stage := range []string{StageStop, StageCommit, StageCI} {
		if res := runTypes(t, r, stage, "a/x.txt"); res.Status != StatusCached {
			t.Fatalf("%s: want a cached result: %+v", stage, res)
		}
		if n := entries(); n != 2 {
			t.Fatalf("%s: a cached result left %d of 2 baseline entries", stage, n)
		}
	}
	// A live run still ratchets: the finding of a/x.txt is really gone.
	testutil.WriteFile(t, dir, "a/x.txt", "good\n")
	runTypes(t, r, StageCI, "a/x.txt", "b/x.txt")
	if n := entries(); n != 1 {
		t.Fatalf("a live run after the fix left %d entries, want 1", n)
	}
}

// A built-in gate checks only the files it is given, so a commit of one file
// keeps the entries of the others, whatever scope the gate declares.
func TestBuiltinShrinksOnlyCheckedFiles(t *testing.T) {
	t.Parallel()
	for _, scope := range []string{ScopeFile, ScopePackage, ScopeRepo} {
		inst, dir := repo(t, map[string]string{"p/a.go": "package p\n\nvar A = 1 //nolint\n", "p/b.go": "package p\n\nvar B = 1 //nolint\n"})
		cfg := cfgOf(t, "[[gate]]\nid = \"suppressions\"\nbuiltin = \"suppressions\"\nscope = \""+scope+"\"\nbaseline = \".strata/baselines/s.json\"\nstages = [\"commit\", \"ci\"]\n")
		ctx := context.Background()
		n, err := AcceptBaseline(ctx, inst, cfg, "suppressions", true)
		if err != nil || n < 2 {
			t.Fatalf("%s: accept: %d %v", scope, n, err)
		}
		r := &Runner{Inst: inst, Cfg: cfg, Ratchet: true}
		runTypes(t, r, StageCommit, "p/a.go")
		b, err := LoadBaseline(filepath.Join(dir, ".strata", "baselines", "s.json"), "suppressions")
		if err != nil || len(b.Entries) != n {
			t.Fatalf("%s: a commit of p/a.go left %+v (%v), want %d entries", scope, b, err, n)
		}
	}
}

// A per-module gate reports pass when only some modules came from the cache;
// that mix keeps the baseline too.
func TestPartlyCachedModulesKeepBaseline(t *testing.T) {
	t.Parallel()
	r, dir, entries := ratchetRepo(t, "module = \"mod\"\n")
	testutil.WriteFile(t, dir, "ignored.txt", "")
	r.Ratchet = false
	runTypes(t, r, StageStop, "a/x.txt")
	sh(t, dir, "rm", "ignored.txt")
	r.Ratchet = true
	if res := runTypes(t, r, StageCI, "a/x.txt", "b/x.txt"); res.Status != StatusPass || res.Baselined != 1 {
		t.Fatalf("want one cached and one live module: %+v", res)
	}
	if n := entries(); n != 2 {
		t.Fatalf("a partly cached run left %d of 2 baseline entries", n)
	}
}
