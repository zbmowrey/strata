package gates

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/scaffold"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const (
	leak     = "PLANTED"
	noteFile = "note.md"
)

// secretsRepo is an instance with a managed gitleaks config and a cache dir.
func secretsRepo(t *testing.T, files map[string]string) (*config.Instance, string) {
	t.Helper()
	all := map[string]string{gitleaksConfig: scaffold.GitleaksHeader + scaffold.GitleaksAllowlist(config.Default().Paths)}
	for k, v := range files {
		all[k] = v
	}
	return repo(t, all)
}

// fakeGitleaks reports every file under its working directory holding
// PLANTED (or ROTATED, once the config names it; nothing, while it says LAX),
// as gitleaks would, and appends the files it was given to a log, one line
// per run. See misbehave for the hook.
func fakeGitleaks(t *testing.T) (bin, log string) {
	t.Helper()
	log = filepath.Join(t.TempDir(), "log")
	return tool(t, gitleaksTool, `conf=.gitleaks.toml
after() { :; }
skip=
[ -f '`+log+`.hook' ] && mv '`+log+`.hook' '`+log+`.ran' && . '`+log+`.ran'
while [ $# -gt 0 ]; do [ "$1" = --config ] && conf=$2; shift; done
word=PLANTED
grep -q ROTATED "$conf" && word='PLANTED|ROTATED'
grep -q LAX "$conf" && word='NOTHING AT ALL'
files=$(find . -name .git -prune -o -path ./.strata -prune -o -type f ! -name .gitleaks.toml -print | sed 's|^\./||' | sort)
echo $files >> '`+log+`'
[ -n "$skip" ] && files=
after
echo "$files" | while read -r f; do grep -lE "$word" "$f"; done 2>/dev/null |
  awk 'BEGIN{printf "["} {printf "%s{\"RuleID\":\"fake\",\"File\":\"%s\",\"StartLine\":1}", (NR>1?",":""), $0} END{print "]"}'`), log
}

// wholeLock stands in for the user's scan lock, which a real scan in another
// repository may hold for minutes. It lies beside the instance.
func wholeLock(inst *config.Instance) string { return inst.Root + ".whole.lock" }

func secretsRunner(inst *config.Instance, bin string, extra ...string) *Runner {
	g := Gate{ID: "secrets", Scope: ScopeRepo, Parser: ParserGitleaks, Timeout: "60s", RepoTarget: ".", Cmd: append([]string{bin, "dir", "{targets}", "--no-banner", "--redact", "--report-format", "json", "--report-path", "-", "--exit-code", "0"}, extra...)}
	g.Stages = []string{StageCommit}
	// An hour ahead, so that files the test just wrote count as settled.
	return &Runner{Inst: inst, Cfg: &Config{Gates: []Gate{g}}, scanLock: wholeLock(inst), Now: func() time.Time { return time.Now().Add(time.Hour) }}
}

// leaks runs the gate and returns the files it reports.
func leaks(t *testing.T, r *Runner) []string {
	t.Helper()
	rep, err := r.Run(t.Context(), Request{Stage: StageCommit, Files: []string{noteFile}})
	if err != nil {
		t.Fatal(err)
	}
	if s := rep.Gates[0].Status; s != StatusPass && s != StatusFail && s != StatusCached {
		t.Fatalf("status %s: %+v", s, rep.Gates[0].Findings)
	}
	out := []string{}
	for _, f := range rep.Gates[0].Findings {
		out = append(out, f.File)
	}
	slices.Sort(out)
	return out
}

func wantLeaks(t *testing.T, r *Runner, want ...string) {
	t.Helper()
	if got := leaks(t, r); !slices.Equal(got, want) {
		t.Fatalf("leaks = %v, want %v", got, want)
	}
}

func scans(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log) //nolint:gosec // G304: the log this test created
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func lastScan(t *testing.T, log string, n int, want string) {
	t.Helper()
	got := scans(t, log)
	if len(got) != n || got[n-1] != want {
		t.Fatalf("scans = %q, want %d ending in %q", got, n, want)
	}
}

func TestSecretsScanOnlyWhatChanged(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok", "a/b.txt": "ok"})
	testutil.WriteFile(t, dir, "ignored.txt", "fine ok")
	bin, log := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	wantLeaks(t, r)
	lastScan(t, log, 1, ".gitignore a/b.txt ignored.txt note.md")

	// Tracked, untracked and git-ignored files are all caught, and only they
	// are scanned; a file with a finding is scanned again every time.
	testutil.WriteFile(t, dir, "a/b.txt", leak)
	testutil.WriteFile(t, dir, "new file.txt", leak)
	testutil.WriteFile(t, dir, "ignored.txt", leak)
	wantLeaks(t, r, "a/b.txt", "ignored.txt", "new file.txt")
	lastScan(t, log, 2, "a/b.txt ignored.txt new file.txt")
	testutil.WriteFile(t, dir, noteFile, "edited")
	wantLeaks(t, r, "a/b.txt", "ignored.txt", "new file.txt")
	lastScan(t, log, 3, "a/b.txt ignored.txt new file.txt note.md")

	// Known clean content needs no scan, wherever its stat went.
	testutil.WriteFile(t, dir, "a/b.txt", "ok")
	testutil.WriteFile(t, dir, "ignored.txt", "fine ok")
	if err := os.Remove(filepath.Join(dir, "new file.txt")); err != nil {
		t.Fatal(err)
	}
	r = secretsRunner(inst, bin)
	leaks(t, r)
	wantLeaks(t, r)
	if left, _ := filepath.Glob(filepath.Join(dir, CacheDir, mirrorPrefix+"*")); len(left) != 0 {
		t.Errorf("mirrors left behind: %v", left)
	}
}

// A same-size rewrite that restores the mtime (cp -p) still moves the ctime.
func TestSecretsScanSeesRestoredMtime(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
	testutil.WriteFile(t, dir, "ignored.txt", strings.Repeat("x", len(leak)))
	p := filepath.Join(dir, "ignored.txt")
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	bin, _ := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	wantLeaks(t, r)
	testutil.WriteFile(t, dir, "ignored.txt", leak)
	if err := os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, noteFile, "another file changed, so the whole result is not reused")
	wantLeaks(t, r, "ignored.txt")
}

func TestSecretsScanRuleChangeRescansAll(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok", "old.txt": "ROTATED"})
	bin, log := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	wantLeaks(t, r)
	conf, err := os.ReadFile(filepath.Join(dir, gitleaksConfig)) //nolint:gosec // G304: the config this test created
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, gitleaksConfig, string(conf)+"# ROTATED\n")
	wantLeaks(t, r, "old.txt")
	lastScan(t, log, 2, ".gitignore note.md old.txt")
	testutil.WriteFile(t, dir, gitleaksIgnore, "x:y:1\n")
	wantLeaks(t, r, "old.txt")
	lastScan(t, log, 3, ".gitignore .gitleaksignore note.md old.txt")
	if sets, _ := filepath.Glob(filepath.Join(dir, CacheDir, cleanPrefix+"*")); len(sets) != 1 {
		t.Errorf("clean sets = %v, want only the current rules'", sets)
	}
}

// Whatever the engine cannot split by file is scanned whole, every time.
func TestSecretsScanFallsBackToWholeTree(t *testing.T) {
	t.Parallel()
	block := scaffold.GitleaksAllowlist(config.Default().Paths)
	for name, tc := range map[string]struct {
		conf  string
		extra []string
		off   bool
	}{
		"unknown flag":  {conf: block, extra: []string{"--max-decode-depth", "2"}},
		"extended file": {conf: "[extend]\npath = \"other.toml\"\n" + block},
		"no block":      {conf: scaffold.GitleaksHeader},
		"broken config": {conf: block + "]"},
		"hidden log":    {conf: block, extra: []string{"--log-level", "error"}},
		"no cache":      {conf: block, off: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inst, dir := repo(t, map[string]string{gitleaksConfig: tc.conf, noteFile: "ok"})
			bin, log := fakeGitleaks(t)
			r := secretsRunner(inst, bin, tc.extra...)
			r.NoCache = tc.off
			wantLeaks(t, r)
			testutil.WriteFile(t, dir, "ignored.txt", leak)
			wantLeaks(t, r, "ignored.txt")
			lastScan(t, log, 2, ".gitignore ignored.txt note.md")
		})
	}
}

func TestSecretsScanWorktreeStartsFromMainCheckout(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok", "a.txt": "ok"})
	bin, log := fakeGitleaks(t)
	wantLeaks(t, secretsRunner(inst, bin))
	linked := filepath.Join(t.TempDir(), "linked")
	sh(t, dir, "git", "worktree", "add", "-q", linked)
	testutil.WriteFile(t, linked, "b.txt", leak)
	other, err := config.Open(linked, "")
	if err != nil {
		t.Fatal(err)
	}
	wantLeaks(t, secretsRunner(other, bin), "b.txt")
	if got := scans(t, log); len(got) != 2 || strings.Contains(got[1], "a.txt") {
		t.Fatalf("worktree scans = %q, want no rescan of a.txt", got)
	}
}

// Runs that start together share one whole scan.
func TestSecretsScanConcurrentRuns(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
	concurrentRuns(t, inst, dir, "60s")
}

// They still do when a scan in another repository holds the user's lock for
// longer than the gate's timeout: only the first run gives up waiting for it.
func TestSecretsScanConcurrentRunsBehindAnotherRepository(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
	other, err := fsutil.TryLock(wholeLock(inst))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Unlock() }()
	concurrentRuns(t, inst, dir, "5s")
}

func concurrentRuns(t *testing.T, inst *config.Instance, dir, timeout string) {
	t.Helper()
	testutil.WriteFile(t, dir, "ignored.txt", leak)
	bin, log := fakeGitleaks(t)
	var wg sync.WaitGroup
	got := make([][]string, 4)
	for i := range got {
		r := secretsRunner(inst, bin)
		r.Cfg.Gates[0].Timeout = timeout
		wg.Go(func() { got[i] = leaks(t, r) })
	}
	wg.Wait()
	for _, g := range got {
		if !slices.Equal(g, []string{"ignored.txt"}) {
			t.Errorf("leaks = %v", g)
		}
	}
	whole := 0
	for _, s := range scans(t, log) {
		if strings.Contains(s, noteFile) {
			whole++
		}
	}
	if whole != 1 {
		t.Errorf("%d whole scans, want 1: %q", whole, scans(t, log))
	}
}

// misbehave makes the next fake scan, and only that one, run sh first. It may
// set skip=1 (no file is read, exit 0) or define after, which runs once the
// rules are read.
func misbehave(t *testing.T, log, sh string) {
	t.Helper()
	if err := os.WriteFile(log+".hook", []byte(sh+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A scan that went wrong but exited 0 must not record a file as clean: the
// secret has to show on the next run, also when only another file changed.
func TestSecretsScanRecordsNothingUnproven(t *testing.T) {
	t.Parallel()
	const tooMany = `skip=1; echo '10:54PM WRN skipping error="open x: too many open files" path=x' >&2`
	for name, tc := range map[string]struct {
		hook  func(dir, tmp string) string
		first bool // misbehave in the first whole scan, not in an incremental one
	}{
		"unopened, whole scan":       {first: true, hook: func(_, _ string) string { return tooMany }},
		"unopened, incremental scan": {hook: func(_, _ string) string { return tooMany }},
		"cache deleted":              {hook: func(dir, _ string) string { return "exec 2>/dev/null; rm -rf '" + dir + "/.strata/cache'" }},
		"rules changed, whole scan":  {first: true, hook: laxFor},
		"rules changed, incremental": {hook: laxFor},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
			bin, log := fakeGitleaks(t)
			r := secretsRunner(inst, bin)
			if !tc.first {
				wantLeaks(t, r)
			}
			testutil.WriteFile(t, dir, "ignored.txt", leak)
			misbehave(t, log, tc.hook(dir, filepath.Dir(log)))
			got := leaks(t, r)
			if _, err := os.Stat(log + ".ran"); err != nil {
				t.Fatal("the hook did not run")
			}
			for _, text := range []string{"edited", "edited again"} {
				testutil.WriteFile(t, dir, noteFile, text)
				wantLeaks(t, r, "ignored.txt")
			}
			// An incremental scan that went wrong is made good at once.
			if !tc.first && !slices.Equal(got, []string{"ignored.txt"}) {
				t.Errorf("leaks in the run that went wrong = %v", got)
			}
		})
	}
}

// laxFor loosens the rules while gitleaks reads them, then puts them back.
func laxFor(dir, tmp string) string {
	conf, saved := "'"+dir+"/"+gitleaksConfig+"'", "'"+tmp+"/saved'"
	return "cp " + conf + " " + saved + "; echo '# LAX' >> " + conf + "; after() { cp " + saved + " " + conf + "; }"
}

// A skip that gitleaks does not log lasts until the next periodic whole scan.
func TestSecretsScanWholeEveryDay(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
	bin, log := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	wantLeaks(t, r)
	testutil.WriteFile(t, dir, "ignored.txt", leak)
	misbehave(t, log, "skip=1")
	wantLeaks(t, r)
	testutil.WriteFile(t, dir, noteFile, "edited")
	wantLeaks(t, r)
	lastScan(t, log, 3, noteFile)
	r.Now = func() time.Time { return time.Now().Add(26 * time.Hour) }
	testutil.WriteFile(t, dir, noteFile, "edited a day later")
	wantLeaks(t, r, "ignored.txt")
	lastScan(t, log, 4, ".gitignore ignored.txt note.md")
	// The clock starts again with that scan.
	testutil.WriteFile(t, dir, noteFile, "edited once more")
	wantLeaks(t, r, "ignored.txt")
	lastScan(t, log, 5, "ignored.txt note.md")
}

func TestReadAll(t *testing.T) {
	t.Parallel()
	for log, want := range map[string]bool{
		"": true,
		"\x1b[90m10:56PM\x1b[0m \x1b[32mINF\x1b[0m \x1b[1mno leaks found\x1b[0m\n": true,
		"10:56PM INF scanned ~52 bytes\n10:56PM WRN leaks found: 12\n":             true,
		"10:56PM DBG skipping empty file path=a\n":                                 true,
		"10:56PM INF ok\n10:56PM WRN skipping file: permission denied path=a\n":    false,
		"10:56PM ERR failed scan directory error=\"x\"\n":                          false,
		"10:56PM WRN partial scan completed\n10:56PM WRN leaks found: 1\n":         false,
		"something else\n": false,
	} {
		if got := readAll([]byte(log)); got != want {
			t.Errorf("readAll(%q) = %v, want %v", log, got, want)
		}
	}
}

// The real tool exits 0 when it runs out of file descriptors. It logs most of
// the files and directories it then skips, but not all (seen on Linux), so
// what is certain is that the next daily whole scan finds everything.
func TestSecretsScanRealGitleaksOutOfFiles(t *testing.T) {
	t.Parallel()
	installed, err := exec.LookPath(gitleaksTool)
	if err != nil {
		t.Skip("gitleaks not installed")
	}
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
	want := []string{}
	for i := range 30 {
		name := fmt.Sprintf("d%02d/ignored.txt", i)
		testutil.WriteFile(t, dir, name, "token = ghp_"+"a8Kq2ZxW9bLm4RtY7uVn"+"3CpD6sEf1GhJ5iQo")
		want = append(want, name)
	}
	once := filepath.Join(t.TempDir(), "limited")
	bin := tool(t, gitleaksTool, "[ -f '"+once+"' ] || { : > '"+once+"'; ulimit -n 6; }\nexec '"+installed+"' \"$@\"")
	r := secretsRunner(inst, bin)
	// What this run reports, and whether it fails, is up to gitleaks.
	if _, err := r.Run(t.Context(), Request{Stage: StageCommit, Files: []string{noteFile}}); err != nil {
		t.Fatal(err)
	}
	r.Now = func() time.Time { return time.Now().Add(26 * time.Hour) }
	testutil.WriteFile(t, dir, noteFile, "edited")
	wantLeaks(t, r, want...)
}

// The real tool agrees with itself: the incremental result is the whole one.
func TestSecretsScanRealGitleaks(t *testing.T) {
	t.Parallel()
	bin, err := exec.LookPath(gitleaksTool)
	if err != nil {
		t.Skip("gitleaks not installed")
	}
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok", "sub/tracked.txt": "ok", "sub/allowed.txt": "ok"})
	r := secretsRunner(inst, bin)
	wantLeaks(t, r)
	// Built at run time, so that this file holds no key.
	key := "token = ghp_" + "a8Kq2ZxW9bLm4RtY7uVn" + "3CpD6sEf1GhJ5iQo"
	testutil.WriteFile(t, dir, "sub/tracked.txt", key)
	testutil.WriteFile(t, dir, "untracked.txt", key)
	testutil.WriteFile(t, dir, "ignored.txt", key)
	testutil.WriteFile(t, dir, "sub/allowed.txt", key)
	testutil.WriteFile(t, dir, "sub/inline.txt", key+" # gitleaks"+":allow")
	raw, err := exec.CommandContext(t.Context(), bin, "dir", dir, "--no-banner", "--redact", "--report-format", "json", "--report-path", "-", "--exit-code", "0").Output() //nolint:gosec // G204: the installed gitleaks
	if err != nil {
		t.Fatal(err)
	}
	var found []struct{ RuleID string }
	if err := json.Unmarshal(raw, &found); err != nil || len(found) != 4 {
		t.Fatalf("whole scan found %d (%v), want 4", len(found), err)
	}
	wantLeaks(t, r, "ignored.txt", "sub/allowed.txt", "sub/tracked.txt", "untracked.txt")
	// The ignore file and the config still apply to the copies.
	testutil.WriteFile(t, dir, gitleaksIgnore, "sub/allowed.txt:"+found[0].RuleID+":1\n")
	wantLeaks(t, r, "ignored.txt", "sub/tracked.txt", "untracked.txt")
	testutil.WriteFile(t, dir, noteFile, "edited")
	wantLeaks(t, r, "ignored.txt", "sub/tracked.txt", "untracked.txt")
	conf := scaffold.GitleaksHeader + scaffold.GitleaksAllowlist(config.Default().Paths)
	testutil.WriteFile(t, dir, gitleaksConfig, conf+"[[allowlists]]\npaths = ['''^(?:\\./)?sub/''']\n")
	wantLeaks(t, r, "ignored.txt", "untracked.txt")
	testutil.WriteFile(t, dir, "sub/tracked.txt", key+"\n")
	wantLeaks(t, r, "ignored.txt", "untracked.txt")
}
