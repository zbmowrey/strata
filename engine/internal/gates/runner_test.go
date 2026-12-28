package gates

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/telemetry"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func cfgOf(t *testing.T, toml string) *Config {
	t.Helper()
	c, err := Parse([]byte(toml))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestFixBeforeCheckAndBlocking(t *testing.T) {
	t.Parallel()
	inst, _ := repo(t, map[string]string{"a.txt": "ok\nUGLY line\nBAD thing\n", "b.txt": "fine\n"})
	fixer := tool(t, "fixer", `for f in "$@"; do grep -v UGLY "$f" > "$f.tmp"; mv "$f.tmp" "$f"; done`)
	ugly, _ := countingGrep(t, "UGLY")
	bad, _ := countingGrep(t, "BAD")
	cfg := cfgOf(t, `
[[gate]]
id = "fmt"
mode = "fix"
stages = ["edit"]
cmd = ["`+fixer+`", "{targets}"]
check_cmd = ["`+ugly+`", "{targets}"]
parser = "lines"
[[gate]]
id = "ugly"
stages = ["edit"]
cmd = ["`+ugly+`", "{targets}"]
parser = "lines"
[[gate]]
id = "bad"
stages = ["edit"]
cmd = ["`+bad+`", "{targets}"]
parser = "lines"
[[gate]]
id = "advice"
blocking = false
stages = ["edit"]
cmd = ["`+bad+`", "{targets}"]
parser = "lines"
[[gate]]
id = "other-stage"
stages = ["ci"]
cmd = ["`+bad+`", "{targets}"]
parser = "lines"
`)
	tel := telemetry.New(inst, nil)
	r := &Runner{Inst: inst, Cfg: cfg, Tel: tel}
	// Without --fix, the fix gate runs its check_cmd and reports UGLY.
	rep, err := r.Run(context.Background(), Request{Stage: StageEdit, Files: []string{"a.txt", "b.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(rep.Blocking); !slices.Equal(got, []string{"bad", "fmt", "ugly"}) {
		t.Fatalf("blocking gates %v", got)
	}
	if len(rep.Advisory) != 1 || rep.Advisory[0].Gate != "advice" {
		t.Fatalf("advisory %v", rep.Advisory)
	}
	// With fix, the formatter runs first so the UGLY check sees fixed files.
	rep, err = r.Run(context.Background(), Request{Stage: StageEdit, Files: []string{"a.txt", "b.txt"}, Fix: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(rep.Blocking); !slices.Equal(got, []string{"bad"}) {
		t.Fatalf("after fix: %v", got)
	}
	if rep.Blocking[0].File != "a.txt" || rep.Blocking[0].Line != 2 {
		t.Fatalf("finding %+v", rep.Blocking[0])
	}
	if !rep.Blocked() || !strings.Contains(Format(rep), "strata gates ✗ 1 blocking finding (edit stage)") {
		t.Fatalf("format:\n%s", Format(rep))
	}
	if _, err := os.Stat(inst.Path(".strata", "telemetry")); err != nil {
		t.Fatal("no gate telemetry")
	}
	if _, err := r.Run(context.Background(), Request{Stage: "bogus"}); err == nil {
		t.Fatal("unknown stage accepted")
	}
}

func ids(fs []findingT) []string {
	var out []string
	for _, f := range fs {
		if !slices.Contains(out, f.Gate) {
			out = append(out, f.Gate)
		}
	}
	slices.Sort(out)
	return out
}

func TestInfrastructureFailures(t *testing.T) {
	t.Parallel()
	inst, _ := repo(t, map[string]string{"a.txt": "x\n"})
	slow := tool(t, "slow", "sleep 5")
	crash := tool(t, "crash", "echo 'panic: boom'; exit 3")
	quiet := tool(t, "quiet", "exit 0")
	// semgrep with a missing --config path: valid, empty SARIF and exit 7.
	sarifErr := tool(t, "sarif-error", `echo '{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"semgrep"}},"results":[]}]}'; exit 7`)
	cfg := cfgOf(t, `
[[gate]]
id = "missing"
cmd = ["definitely-not-installed-strata-tool", "{targets}"]
[[gate]]
id = "slow"
cmd = ["`+slow+`"]
timeout = "1s"
[[gate]]
id = "crash"
cmd = ["`+crash+`"]
parser = "golangci-json"
[[gate]]
id = "quiet"
cmd = ["`+quiet+`"]
parser = "golangci-json"
[[gate]]
id = "sarif-error"
cmd = ["`+sarifErr+`"]
parser = "semgrep-sarif"
severity = "warning"
`)
	r := &Runner{Inst: inst, Cfg: cfg, NoCache: true}
	start := time.Now()
	rep, err := r.Run(context.Background(), Request{Stage: StageStop, Files: []string{"a.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("timeout not enforced")
	}
	status := map[string]string{}
	for _, g := range rep.Gates {
		status[g.ID] = g.Status
	}
	want := map[string]string{"missing": StatusMissing, "slow": StatusTimeout, "crash": StatusError, "quiet": StatusPass, "sarif-error": StatusError}
	for k, v := range want {
		if status[k] != v {
			t.Errorf("%s: status %s want %s", k, status[k], v)
		}
	}
	if got := ids(rep.Blocking); !slices.Equal(got, []string{"crash", "sarif-error"}) {
		t.Fatalf("only the tool failures block: %v", got)
	}
	for _, f := range rep.Blocking {
		if f.FixHint != crashedHint(&Gate{ID: f.Gate}) {
			t.Errorf("%s: hint %q", f.Gate, f.FixHint)
		}
	}
}

func TestCacheHit(t *testing.T) {
	t.Parallel()
	inst, dir := repo(t, map[string]string{"a.txt": "BAD\n", "conf.yml": "v1\n"})
	bad, counter := countingGrep(t, "BAD")
	cfg := cfgOf(t, `
[[gate]]
id = "bad"
cmd = ["`+bad+`", "{targets}"]
parser = "lines"
config_files = ["conf.yml"]
`)
	r := &Runner{Inst: inst, Cfg: cfg}
	run := func() *Report {
		rep, err := r.Run(context.Background(), Request{Stage: StageStop, Files: []string{"a.txt"}})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	first, second := run(), run()
	if runs(t, counter) != 1 || second.Gates[0].Status != StatusCached || len(second.Blocking) != 1 || first.Gates[0].Status != StatusFail {
		t.Fatalf("runs=%d statuses %s/%s", runs(t, counter), first.Gates[0].Status, second.Gates[0].Status)
	}
	testutil.WriteFile(t, dir, "a.txt", "BAD\nBAD\n")
	if rep := run(); runs(t, counter) != 2 || len(rep.Blocking) != 2 {
		t.Fatal("content change did not invalidate the cache")
	}
	testutil.WriteFile(t, dir, "conf.yml", "v2\n")
	run()
	if runs(t, counter) != 3 {
		t.Fatal("config change did not invalidate the cache")
	}
}

func TestCacheMaxAge(t *testing.T) {
	t.Parallel()
	inst, _ := repo(t, map[string]string{"a.txt": "BAD\n"})
	bad, counter := countingGrep(t, "BAD")
	cfg := cfgOf(t, `
[[gate]]
id = "bad"
cmd = ["`+bad+`", "{targets}"]
parser = "lines"
cache_max_age = "24h"
`)
	r := &Runner{Inst: inst, Cfg: cfg}
	run := func() string {
		rep, err := r.Run(context.Background(), Request{Stage: StageStop, Files: []string{"a.txt"}})
		if err != nil {
			t.Fatal(err)
		}
		return rep.Gates[0].Status
	}
	run()
	if st := run(); st != StatusCached || runs(t, counter) != 1 {
		t.Fatalf("fresh entry should hit: %s runs=%d", st, runs(t, counter))
	}
	old := time.Now().Add(-25 * time.Hour)
	ents, _ := filepath.Glob(filepath.Join(inst.Root, filepath.FromSlash(CacheDir), "bad-*.json"))
	if len(ents) != 1 {
		t.Fatalf("want one cache entry, got %v", ents)
	}
	if err := os.Chtimes(ents[0], old, old); err != nil {
		t.Fatal(err)
	}
	if st := run(); st == StatusCached || runs(t, counter) != 2 {
		t.Fatalf("entry older than cache_max_age must re-run the tool: %s runs=%d", st, runs(t, counter))
	}
	if st := run(); st != StatusCached || runs(t, counter) != 2 {
		t.Fatalf("re-run result should be cached again: %s runs=%d", st, runs(t, counter))
	}
}

func TestCacheMaxAgeInvalid(t *testing.T) {
	t.Parallel()
	g := &Gate{ID: "x", Cmd: []string{"true"}, CacheMaxAge: "soon"}
	g.defaults()
	if g.validate() == nil {
		t.Fatal("invalid cache_max_age accepted")
	}
}

func TestCacheConfigDirectory(t *testing.T) {
	t.Parallel()
	inst, dir := repo(t, map[string]string{"a.txt": "BAD\n", "rules/one.yml": "v1\n"})
	bad, counter := countingGrep(t, "BAD")
	cfg := cfgOf(t, `
[[gate]]
id = "bad"
cmd = ["`+bad+`", "{targets}"]
parser = "lines"
config_files = ["rules/"]
`)
	r := &Runner{Inst: inst, Cfg: cfg}
	run := func() {
		if _, err := r.Run(context.Background(), Request{Stage: StageStop, Files: []string{"a.txt"}}); err != nil {
			t.Fatal(err)
		}
	}
	run()
	run()
	if runs(t, counter) != 1 {
		t.Fatal("unchanged directory missed the cache")
	}
	testutil.WriteFile(t, dir, "rules/two.yml", "v1\n")
	run()
	if runs(t, counter) != 2 {
		t.Fatal("a file added to a config directory did not invalidate the cache")
	}
	testutil.WriteFile(t, dir, "rules/one.yml", "v2\n")
	run()
	if runs(t, counter) != 3 {
		t.Fatal("a changed file in a config directory did not invalidate the cache")
	}
}

// A repo-scope tool that walks the working tree reads gitignored files, so
// they must key the cache; strata's own cache and telemetry writes must not.
// The tool is configured not to read strata's derived data (as the managed
// .gitleaks.toml block does for gitleaks): the engine never drops findings.
func TestCacheRepoScopeIgnoredFiles(t *testing.T) {
	t.Parallel()
	inst, dir := repo(t, map[string]string{"a.txt": "ok\n"})
	bad, counter := countingGrep(t, "BAD")
	cfg := cfgOf(t, `
[[gate]]
id = "bad"
scope = "repo"
cmd = ["`+bad+`", "-r", "--exclude-dir=.strata", "--exclude-dir=.venv", "--exclude-dir=target", "{targets}"]
parser = "lines"
`)
	r := &Runner{Inst: inst, Cfg: cfg}
	run := func() *Report {
		t.Helper()
		rep, err := r.Run(context.Background(), Request{Stage: StageStop, Files: []string{"a.txt"}})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	expect := func(n int, why string) {
		t.Helper()
		if got := runs(t, counter); got != n {
			t.Fatalf("%s: runs=%d want %d", why, got, n)
		}
	}
	run()
	run()
	expect(1, "unchanged tree (after the gate wrote its own cache entry) missed the cache")
	testutil.WriteFile(t, dir, "ignored.txt", "BAD\n")
	if rep := run(); len(rep.Blocking) != 1 {
		t.Fatalf("finding in an added ignored file: %+v", rep.Blocking)
	}
	expect(2, "an added ignored file did not invalidate the cache")
	testutil.WriteFile(t, dir, "ignored.txt", "BAD\nBAD\n")
	run()
	expect(3, "a resized ignored file did not invalidate the cache")
	// A same-size rewrite is seen through the mtime alone.
	ign := filepath.Join(dir, "ignored.txt")
	fi, err := os.Stat(ign)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, "ignored.txt", "BAD\nBAX\n")
	later := fi.ModTime().Add(time.Second)
	if err := os.Chtimes(ign, later, later); err != nil {
		t.Fatal(err)
	}
	if rep := run(); len(rep.Blocking) != 1 {
		t.Fatalf("same-size rewrite replayed stale findings: %+v", rep.Blocking)
	}
	expect(4, "a same-size rewrite with a new mtime did not invalidate the cache")
	if err := os.Remove(ign); err != nil {
		t.Fatal(err)
	}
	if rep := run(); len(rep.Blocking) != 0 {
		t.Fatalf("stale finding replayed after the ignored file was removed: %+v", rep.Blocking)
	}
	// Removal restores the first run's tree, so its clean cached result is the right answer.
	expect(4, "the original tree did not hit its cached result")
	// Everything strata writes during a hook-driven gate cycle, all gitignored
	// as in a real instance: cache, telemetry, index, Stop/Bash hook session
	// state, garden lapses, built scripts, worktrees.
	for i, rel := range []string{
		".strata/cache/other/x.json",
		".strata/telemetry/2026-12.jsonl",
		".strata/index.db",
		".strata/index.db-wal",
		".strata/session/abc.json",
		".strata/garden/lapses.jsonl",
		".strata/bin/tool",
		".strata/cargo-target/debug/x",
		".strata/worktrees/w/a.txt",
		"scripts/.venv/lib/x.py",
		"scripts/media/arr/target/x",
	} {
		for range 2 {
			testutil.WriteFile(t, dir, rel, strings.Repeat("BAD\n", i+1))
			if rep := run(); len(rep.Blocking) != 0 {
				t.Fatalf("findings in strata's derived data %s: %+v", rel, rep.Blocking)
			}
			expect(4, "a write to strata's derived data "+rel+" invalidated the cache")
		}
	}
	// The user's private notes stay scanned and keyed.
	testutil.WriteFile(t, dir, "knowledge/_private/k.md", "BAD\n")
	if rep := run(); len(rep.Blocking) != 1 {
		t.Fatalf("knowledge/_private/ not scanned: %+v", rep.Blocking)
	}
	expect(5, "a write to knowledge/_private/ did not invalidate the cache")
}

// TestCacheRepoScopeExcludedIgnored: a repo-scope tool runs on its whole
// workdir, so it reads (and reports) files in a gitignored directory the
// gate excludes. The cache key must cover them too: adding one must miss
// the cache so its finding is reported, never hidden behind a clean hit.
func TestCacheRepoScopeExcludedIgnored(t *testing.T) {
	t.Parallel()
	inst, dir := repo(t, map[string]string{"a.txt": "ok\n"})
	bad, counter := countingGrep(t, "BAD")
	cfg := cfgOf(t, `
[[gate]]
id = "bad"
scope = "repo"
cmd = ["`+bad+`", "-r", "{targets}"]
parser = "lines"
exclude = ["**/node_modules/**"]
`)
	run := func() *Report {
		t.Helper()
		r := &Runner{Inst: inst, Cfg: cfg}
		rep, err := r.Run(context.Background(), Request{Stage: StageStop, Files: []string{"a.txt"}})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	testutil.WriteFile(t, dir, "node_modules/p/ok.txt", "ok\n")
	if rep := run(); len(rep.Blocking) != 0 {
		t.Fatalf("clean tree has findings: %+v", rep.Blocking)
	}
	if rep := run(); rep.Gates[0].Status != StatusCached {
		t.Fatalf("unchanged tree: status %s, want cached", rep.Gates[0].Status)
	}
	testutil.WriteFile(t, dir, "node_modules/x.txt", "BAD\n")
	rep := run()
	if got := runs(t, counter); got != 2 {
		t.Fatalf("runs=%d want 2: a file added under an excluded, ignored node_modules/ did not change the key", got)
	}
	if len(rep.Blocking) != 1 || rep.Blocking[0].File != "node_modules/x.txt" {
		t.Fatalf("finding the tool reported in node_modules/: %+v", rep.Blocking)
	}
}

// TestRepoScopeKeepsFindingsOutsideAppliesTo: findings a repo-scope tool
// reports are never filtered by applies_to/exclude, so a failing tool fails
// the gate even when its only finding is in an excluded path.
func TestRepoScopeKeepsFindingsOutsideAppliesTo(t *testing.T) {
	t.Parallel()
	inst, _ := repo(t, map[string]string{"a.txt": "ok\n"})
	bin := tool(t, "fails", "printf '%s\\n' 'node_modules/x.txt:1: BAD'\nexit 2")
	cfg := cfgOf(t, `
[[gate]]
id = "bad"
scope = "repo"
cmd = ["`+bin+`"]
parser = "lines"
exclude = ["**/node_modules/**"]
`)
	r := &Runner{Inst: inst, Cfg: cfg, NoCache: true}
	rep, err := r.Run(context.Background(), Request{Stage: StageStop, Files: []string{"a.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if st := rep.Gates[0].Status; st == StatusPass || len(rep.Blocking) != 1 {
		t.Fatalf("status=%s blocking=%+v: a failing tool passed", st, rep.Blocking)
	}
}

// TestRepoScopeKeepsDerivedFindings: the engine never drops a tool's
// findings for being in strata's derived data; keeping the tool out of it
// is the tool's config (the managed .gitleaks.toml block).
func TestRepoScopeKeepsDerivedFindings(t *testing.T) {
	t.Parallel()
	inst, _ := repo(t, map[string]string{"a.txt": "ok\n"})
	bin := tool(t, "t", "printf '%s\\n' '.strata/telemetry/2026-12.jsonl:1: BAD'\nexit 1")
	cfg := cfgOf(t, `
[[gate]]
id = "g"
scope = "repo"
cmd = ["`+bin+`"]
parser = "lines"
`)
	r := &Runner{Inst: inst, Cfg: cfg, NoCache: true}
	rep, err := r.Run(context.Background(), Request{Stage: StageStop, Files: []string{"a.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if st := rep.Gates[0].Status; st != StatusFail || len(rep.Blocking) != 1 || rep.Blocking[0].File != ".strata/telemetry/2026-12.jsonl" {
		t.Fatalf("status=%s blocking=%+v", st, rep.Blocking)
	}
}

// TestCacheRepoScopeUnmatchedGitFiles: the tool reads every git-listed file
// in its workdir, so files applies_to or exclude leave out still key the
// result: editing one must re-run the tool, never replay a cached pass.
func TestCacheRepoScopeUnmatchedGitFiles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, filter, req, edit string
	}{
		{"excluded tracked file", `exclude = ["vendor/**"]`, "a.txt", "vendor/v.txt"},
		{"file outside applies_to", `applies_to = ["**/*.go"]`, "main.go", "a.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			inst, dir := repo(t, map[string]string{"a.txt": "ok\n", "main.go": "package main\n", "vendor/v.txt": "ok\n"})
			bad, counter := countingGrep(t, "BAD")
			cfg := cfgOf(t, `
[[gate]]
id = "bad"
scope = "repo"
cmd = ["`+bad+`", "-r", "{targets}"]
parser = "lines"
`+tc.filter+`
`)
			run := func() *Report {
				t.Helper()
				r := &Runner{Inst: inst, Cfg: cfg}
				rep, err := r.Run(context.Background(), Request{Stage: StageStop, Files: []string{tc.req}})
				if err != nil {
					t.Fatal(err)
				}
				return rep
			}
			if rep := run(); len(rep.Blocking) != 0 {
				t.Fatalf("clean tree has findings: %+v", rep.Blocking)
			}
			if rep := run(); rep.Gates[0].Status != StatusCached {
				t.Fatalf("unchanged tree: status %s, want cached", rep.Gates[0].Status)
			}
			testutil.WriteFile(t, dir, tc.edit, "BAD\n")
			rep := run()
			if got := runs(t, counter); got != 2 {
				t.Fatalf("runs=%d want 2: an edit to %s replayed the cached pass", got, tc.edit)
			}
			if len(rep.Blocking) != 1 || rep.Blocking[0].File != tc.edit {
				t.Fatalf("finding the tool reported in %s: %+v", tc.edit, rep.Blocking)
			}
		})
	}
}

// TestRepoContent: the walk covers every ignored file under the workdir,
// excluded ones included, skips .git and strata's derived data, and runs
// once per workdir until reset.
func TestRepoContent(t *testing.T) {
	t.Parallel()
	inst, dir := repo(t, map[string]string{"sub/a.txt": "ok\n", "b.txt": "ok\n"})
	testutil.WriteFile(t, dir, "sub/ignored.txt", "x\n")
	testutil.WriteFile(t, dir, "ignored.txt", "x\n")
	testutil.WriteFile(t, dir, "sub/node_modules/p/x.txt", "x\n")
	testutil.WriteFile(t, dir, ".strata/telemetry/t.jsonl", "x\n")
	g := &Gate{ID: "g", Scope: ScopeRepo, Workdir: "sub", Exclude: []string{"**/node_modules/**"}}
	r := &Runner{Inst: inst}
	ignored := r.repoContent(context.Background(), g)
	tracked := ignored.tracked
	var rels []string
	for _, f := range ignored.ignored {
		rels = append(rels, f.rel)
	}
	if !slices.Equal(tracked, []string{"sub/a.txt"}) || !slices.Equal(rels, []string{"sub/ignored.txt", "sub/node_modules/p/x.txt"}) {
		t.Fatalf("tracked=%v ignored=%v", tracked, rels)
	}
	all := r.repoContent(context.Background(), &Gate{ID: "h", Scope: ScopeRepo})
	for _, f := range all.ignored {
		if strings.HasPrefix(f.rel, ".strata/") || strings.HasPrefix(f.rel, ".git/") {
			t.Errorf("walk keyed %s", f.rel)
		}
	}
	// The walk is shared: a file added mid-Run is not seen until reset.
	testutil.WriteFile(t, dir, "sub/node_modules/late.txt", "x\n")
	if again := r.repoContent(context.Background(), g); again != ignored {
		t.Fatal("walk ran twice in one Run")
	}
	r.tree.reset()
	if again := r.repoContent(context.Background(), g); len(again.ignored) != len(ignored.ignored)+1 || again.digest == ignored.digest {
		t.Fatalf("reset did not re-walk: %d files", len(again.ignored))
	}
}

// TestRepoContentTrackedDigest: the content digest of git-listed files
// skips strata's derived data even when it is force-tracked, and skips a
// git-listed directory (a nested repository's gitlink), whose files the
// walk keys instead.
func TestRepoContentTrackedDigest(t *testing.T) {
	t.Parallel()
	inst, dir := repo(t, map[string]string{"a.txt": "ok\n"})
	testutil.WriteFile(t, dir, ".strata/telemetry/t.jsonl", "x\n")
	sh(t, dir, "git", "add", "-f", ".strata/telemetry/t.jsonl")
	testutil.WriteFile(t, dir, "nested/n.txt", "n\n")
	sh(t, filepath.Join(dir, "nested"), "git", "init", "-q")
	sh(t, filepath.Join(dir, "nested"), "git", "add", "-A")
	sh(t, filepath.Join(dir, "nested"), "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "n")
	sh(t, dir, "git", "add", "nested")
	r := &Runner{Inst: inst}
	g := &Gate{ID: "g", Scope: ScopeRepo}
	s := r.repoContent(context.Background(), g)
	if slices.Contains(s.tracked, ".strata/telemetry/t.jsonl") || slices.Contains(s.tracked, "nested") {
		t.Fatalf("tracked digest covers derived data or a gitlink: %v", s.tracked)
	}
	if !slices.ContainsFunc(s.ignored, func(f diskFile) bool { return f.rel == "nested/n.txt" }) {
		t.Fatalf("walk did not key the nested repository's files: %+v", s.ignored)
	}
	// Rewriting the force-tracked derived file leaves the key unchanged.
	testutil.WriteFile(t, dir, ".strata/telemetry/t.jsonl", "changed\n")
	r.tree.reset()
	if again := r.repoContent(context.Background(), g); again.trackedDigest != s.trackedDigest || again.digest != s.digest {
		t.Fatal("a write to force-tracked derived data changed the key")
	}
}

// TestWorkdirCleaned: workdir = "./sub/" is the same directory as "sub",
// so the gate matches sub's files and the repo-scope key content-hashes
// the files git lists there (not size and mtime as if they were ignored).
func TestWorkdirCleaned(t *testing.T) {
	t.Parallel()
	inst, _ := repo(t, map[string]string{"sub/a.txt": "ok\n", "b.txt": "ok\n"})
	for _, w := range []string{"./sub", "./sub/", "sub/./", "sub//"} {
		cfg := cfgOf(t, "[[gate]]\nid = \"g\"\nscope = \"repo\"\ncmd = [\"true\"]\nworkdir = \""+w+"\"\n")
		g := &cfg.Gates[0]
		if g.Workdir != "sub" || !g.Matches("sub/a.txt") {
			t.Fatalf("workdir %q -> %q", w, g.Workdir)
		}
		s := (&Runner{Inst: inst}).repoContent(context.Background(), g)
		if !slices.Equal(s.tracked, []string{"sub/a.txt"}) || len(s.ignored) != 0 {
			t.Fatalf("workdir %q: tracked=%v ignored=%+v", w, s.tracked, s.ignored)
		}
	}
}

// TestRepoScopeGitFailureSkipsCache: when git cannot list the files, the
// snapshot would key tracked content by size and mtime only, so the gate
// runs uncached every time (fail closed to a miss) instead of degrading.
func TestRepoScopeGitFailureSkipsCache(t *testing.T) {
	t.Parallel()
	inst, dir := repo(t, map[string]string{"a.txt": "ok\n"})
	if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, ".git", "gitdir: "+filepath.Join(dir, "missing")+"\n")
	bad, counter := countingGrep(t, "BAD")
	cfg := cfgOf(t, `
[[gate]]
id = "bad"
scope = "repo"
cmd = ["`+bad+`", "-r", "--exclude-dir=.strata", "{targets}"]
parser = "lines"
`)
	r := &Runner{Inst: inst, Cfg: cfg}
	if s := r.repoContent(context.Background(), &cfg.Gates[0]); s.err == nil {
		t.Fatal("a failed git listing left no error on the snapshot")
	}
	for range 2 {
		if _, err := r.Run(context.Background(), Request{Stage: StageStop, Files: []string{"a.txt"}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := runs(t, counter); got != 2 {
		t.Fatalf("runs=%d want 2: a failed git listing must not cache", got)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, filepath.FromSlash(CacheDir))); len(entries) != 0 {
		t.Fatalf("cached a result keyed without git: %d entries", len(entries))
	}
}

func TestDerived(t *testing.T) {
	t.Parallel()
	d := derivedFor(config.Default().Paths)
	for rel, want := range map[string]bool{
		".strata/telemetry/x.jsonl": true, ".strata/index.db-wal": true, ".strata/index.lock": true,
		"scripts/a/b/target/x": true, "scripts/.venv/lib/x.py": true, ".strata/worktrees/w/a": true,
		"knowledge/_private/k.md": false, ".env": false, ".strata/config.toml": false, "target/x": false,
		".strata/cachex/y": false,
	} {
		if got := d.has(rel); got != want {
			t.Errorf("has(%q)=%v want %v", rel, got, want)
		}
	}
	for rel, want := range map[string]bool{".strata/cache": true, "scripts/x/target": true, ".strata": false, "knowledge/_private": false} {
		if got := d.isDir(rel); got != want {
			t.Errorf("isDir(%q)=%v want %v", rel, got, want)
		}
	}
}

func TestBaselineRatchet(t *testing.T) {
	t.Parallel()
	inst, dir := repo(t, map[string]string{"a.go": "package a\n\nfunc F() {\n\tBAD one\n\tBAD two\n}\n"})
	bad, _ := countingGrep(t, "BAD")
	cfg := cfgOf(t, `
[[gate]]
id = "bad"
cmd = ["`+bad+`", "{targets}"]
parser = "lines"
lines_regex = '^(?P<file>[^:]+):(?P<line>\d+):(?P<message>.*)$'
baseline = ".strata/baselines/bad.json"
stages = ["stop", "ci"]
`)
	ctx := context.Background()
	// Recording requires --accept.
	n, err := AcceptBaseline(ctx, inst, cfg, "bad", false)
	if err != nil || n != 2 {
		t.Fatalf("dry run: %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".strata", "baselines", "bad.json")); !os.IsNotExist(err) {
		t.Fatal("dry run wrote the baseline")
	}
	if n, err = AcceptBaseline(ctx, inst, cfg, "bad", true); err != nil || n != 2 {
		t.Fatalf("accept: %d %v", n, err)
	}
	r := &Runner{Inst: inst, Cfg: cfg, Ratchet: true, NoCache: true}
	run := func() *Report {
		rep, err := r.Run(ctx, Request{Stage: StageStop, Files: []string{"a.go"}})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	if rep := run(); rep.Blocked() || rep.Baselined != 2 {
		t.Fatalf("baselined findings blocked: %+v", rep)
	}
	// A new finding blocks; an unrelated line shift keeps the old ones baselined.
	testutil.WriteFile(t, dir, "a.go", "package a\n\n// shifted\nfunc F() {\n\tBAD one\n\tBAD two\n\tBAD three\n}\n")
	rep := run()
	if len(rep.Blocking) != 1 || rep.Baselined != 2 || !strings.Contains(rep.Blocking[0].Message, "three") {
		t.Fatalf("new finding: %+v", rep)
	}
	// Fixing a baselined finding shrinks the baseline (the ratchet).
	testutil.WriteFile(t, dir, "a.go", "package a\n\nfunc F() {\n\tBAD one\n}\n")
	if rep := run(); rep.Blocked() || rep.Baselined != 1 {
		t.Fatalf("after fix: %+v", rep)
	}
	b, err := LoadBaseline(filepath.Join(dir, ".strata", "baselines", "bad.json"), "bad")
	if err != nil || len(b.Entries) != 1 {
		t.Fatalf("baseline not shrunk: %+v %v", b, err)
	}
	// A degraded run (the baselined finding vanishes but a new one appears) must not shrink it.
	testutil.WriteFile(t, dir, "a.go", "package a\n\nfunc F() {\n\tBAD import unresolved\n}\n")
	if rep := run(); len(rep.Blocking) != 1 || rep.Baselined != 0 {
		t.Fatalf("degraded run: %+v", rep)
	}
	if b, err = LoadBaseline(filepath.Join(dir, ".strata", "baselines", "bad.json"), "bad"); err != nil || len(b.Entries) != 1 {
		t.Fatalf("degraded run shrank the baseline: %+v %v", b, err)
	}
	testutil.WriteFile(t, dir, "a.go", "package a\n\nfunc F() {\n\tBAD one\n}\n")
	// The edit hook path (Ratchet false) never rewrites baselines.
	if n, _ := AcceptBaseline(ctx, inst, cfg, "bad", false); n != 0 {
		t.Fatalf("nothing new expected, got %d", n)
	}
	if _, err := AcceptBaseline(ctx, inst, cfg, "nope", true); err == nil {
		t.Fatal("unknown gate")
	}
	cfg.Gates[0].Baseline = ""
	if _, err := AcceptBaseline(ctx, inst, cfg, "bad", true); err == nil {
		t.Fatal("gate without baseline file")
	}
}

func TestBuiltinsAndWorkdir(t *testing.T) {
	t.Parallel()
	inst, dir := repo(t, map[string]string{
		"engine/go.mod":           "module example.com/eng\n\ngo 1.26\n",
		"engine/p/x.go":           "package p\n\nfunc X() {} //nolint\n",
		"knowledge/a/b/broken.md": "---\nid: broken\n---\nbody\n",
		"engine/p/clean.go":       "package p\n",
	})
	gotest := tool(t, "gotest", `printf '%s\n' '{"Action":"output","Package":"example.com/eng/p","Test":"TestX","Output":"    x_test.go:9: nope\n"}'
echo '{"Action":"fail","Package":"example.com/eng/p","Test":"TestX"}'
echo '{"Action":"fail","Package":"example.com/eng/p"}'
exit 1`)
	rel := tool(t, "relpaths", `echo "p/x.go:3:1: from workdir"`)
	testutil.WriteFile(t, dir, File, `
[[gate]]
id = "suppressions"
builtin = "suppressions"
stages = ["edit"]
[[gate]]
id = "strata-lint"
builtin = "strata-lint"
applies_to = ["knowledge/**/*.md"]
stages = ["edit"]
[[gate]]
id = "go-test"
scope = "package"
workdir = "engine"
applies_to = ["engine/**/*.go"]
cmd = ["`+gotest+`", "{targets}"]
parser = "go-test-json"
stages = ["edit"]
[[gate]]
id = "rel"
workdir = "engine"
applies_to = ["engine/**/*.go"]
cmd = ["`+rel+`"]
parser = "lines"
stages = ["edit"]
`)
	rep, err := RunStage(context.Background(), inst, StageEdit, []string{"engine/p/clean.go", "engine/p/x.go", "knowledge/a/b/broken.md"},
		StageOptions{NoCache: true, Session: "s1", Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range append(rep.Blocking, rep.Advisory...) {
		files[f.Gate] = f.File
	}
	want := map[string]string{"suppressions": "engine/p/x.go", "strata-lint": "knowledge/a/b/broken.md", "go-test": "engine/p/x_test.go", "rel": "engine/p/x.go"}
	for g, f := range want {
		if files[g] != f {
			t.Errorf("%s finding file %q want %q (all: %v)", g, files[g], f, files)
		}
	}
}

func TestSetHashIgnoresPositions(t *testing.T) {
	t.Parallel()
	a := []findingT{{Gate: "g", Rule: "r", File: "f", Message: "m", Line: 1}, {Gate: "g", Rule: "s", File: "f", Message: "n"}}
	b := []findingT{{Gate: "g", Rule: "s", File: "f", Message: "n", Line: 9}, {Gate: "g", Rule: "r", File: "f", Message: "m", Line: 2}}
	if SetHash(a) != SetHash(b) || SetHash(a) == SetHash(a[:1]) {
		t.Fatal("SetHash")
	}
}

func TestModuleGatesRunPerModule(t *testing.T) {
	t.Parallel()
	inst, dir := repo(t, map[string]string{
		"scripts/go.mod":     "module example.com/s\n\ngo 1.26\n",
		"scripts/a/main.go":  "package main\n",
		"tools/x/go.mod":     "module example.com/x\n\ngo 1.26\n",
		"tools/x/y/z.go":     "package y\n",
		"loose/no_module.go": "package loose\n",
	})
	// Reports one finding per run: the workdir it ran in and its targets.
	where := tool(t, "where", `printf 'main.go:1:1: ran in %s with %s\n' "$(basename "$PWD")" "$*"`)
	testutil.WriteFile(t, dir, File, `
[[gate]]
id = "mod"
scope = "repo"
repo_target = "./..."
module = "go.mod"
applies_to = ["**/*.go"]
cmd = ["`+where+`", "{targets}"]
parser = "lines"
stages = ["edit"]
`)
	rep, err := RunStage(context.Background(), inst, StageEdit, []string{"scripts/a/main.go", "tools/x/y/z.go", "loose/no_module.go"},
		StageOptions{NoCache: true, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	var msgs []string
	for _, f := range append(rep.Blocking, rep.Advisory...) {
		msgs = append(msgs, f.File+": "+f.Message)
	}
	slices.Sort(msgs)
	want := []string{"scripts/main.go: ran in scripts with ./...", "tools/x/main.go: ran in x with ./..."}
	if !slices.Equal(msgs, want) {
		t.Fatalf("per-module runs:\n got %v\nwant %v", msgs, want)
	}
	if _, err := Parse([]byte("[[gate]]\nid = \"m\"\ncmd = [\"x\"]\nmodule = \"go.mod\"\nworkdir = \"a\"\n")); err == nil {
		t.Fatal("module + workdir accepted")
	}
}

func TestGolangciZeroExitCache(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, stdout, status string
	}{
		{"truncated", `{"Issues":[{"Text":"private-marker"`, StatusError},
		{"empty", `{"Issues":[]}`, StatusPass},
		{"finding", `{"Issues":[{"FromLinter":"vet","Text":"problem","Pos":{"Filename":"a.go","Line":1}}]}`, StatusFail},
		{"quiet", "", StatusPass},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst, _ := repo(t, map[string]string{"a.go": "package a\n"})
			counter := filepath.Join(t.TempDir(), "runs")
			bin := tool(t, "lint", `echo run >> "`+counter+`"
printf '%s' '`+tc.stdout+`'`)
			cfg := cfgOf(t, `
[[gate]]
id = "lint"
cmd = ["`+bin+`"]
parser = "golangci-json"
`)
			r := Runner{Inst: inst, Cfg: cfg}
			for i := 1; i <= 2; i++ {
				rep, err := r.Run(t.Context(), Request{Stage: StageStop, Files: []string{"a.go"}})
				if err != nil {
					t.Fatal(err)
				}
				g := rep.Gates[0]
				want, count := tc.status, 1
				if want == StatusError {
					count = i
					if !strings.Contains(Format(rep), "--output.json.path=stdout") || strings.Contains(Format(rep), "private-marker") {
						t.Error("missing safe JSON output guidance")
					}
					if len(g.Findings) != 1 || g.Findings[0].Rule != ruleCrashed || strings.Contains(g.Findings[0].Message, "private-marker") {
						t.Errorf("run %d: expected a sanitized tool error", i)
					}
				} else if i == 2 {
					want = StatusCached
				}
				if g.Status != want || runs(t, counter) != count {
					t.Errorf("run %d: status %s, executions %d, want %s and %d", i, g.Status, runs(t, counter), want, count)
				}
				if tc.status == StatusFail && (len(g.Findings) != 1 || g.Findings[0].Message != "problem") {
					t.Errorf("run %d: lost valid finding", i)
				}
			}
		})
	}
}

func TestBrokenReportBaseline(t *testing.T) {
	t.Parallel()
	inst, _ := repo(t, map[string]string{"a.go": "package a\n"})
	bin := tool(t, "lint", `echo '{"Issues":'`)
	cfg := cfgOf(t, `
[[gate]]
id = "lint"
cmd = ["`+bin+`"]
parser = "golangci-json"
baseline = "baseline.json"
`)
	for _, accept := range []bool{false, true} {
		if n, err := AcceptBaseline(t.Context(), inst, cfg, "lint", accept); err == nil || n != 0 {
			t.Errorf("accepted tool failure: %d %v", n, err)
		}
	}
	r := Runner{Inst: inst, Cfg: cfg}
	req := Request{Stage: StageStop, Files: []string{"a.go"}}
	_, fs := cfg.Gates[0].parseResult(Output{Stdout: []byte(`{"Issues":`)})
	b := Baseline{Gate: "lint", Entries: []BaselineEntry{{Rule: ruleCrashed, Fingerprint: NewFingerprinter(inst.Root).Of(&fs[0])}}}
	if err := b.Save(inst.Path("baseline.json")); err != nil {
		t.Fatal(err)
	}
	rep, err := r.Run(t.Context(), req)
	if err != nil || !rep.Blocked() {
		t.Errorf("legacy baseline hid failure: %v", err)
	}
}
