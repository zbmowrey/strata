package gates

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/scaffold"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const leakFile = "leak.txt"

// stagedRun runs the commit stage as `strata check --staged` does.
func stagedRun(t *testing.T, r *Runner) GateResult {
	t.Helper()
	files, err := Files(t.Context(), r.Inst.Root, SelectStaged, nil)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := r.Run(t.Context(), Request{Stage: StageCommit, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(r.Inst.Path(filepath.FromSlash(CacheDir), stagedPrefix+"*")); len(left) > 0 {
		t.Errorf("staged content left behind: %v", left)
	}
	return rep.Gates[0]
}

func wantStaged(t *testing.T, r *Runner, want ...string) {
	t.Helper()
	res := stagedRun(t, r)
	got := make([]string, 0, len(res.Findings))
	for _, f := range res.Findings {
		if f.Rule != "fake" || f.Gate != "secrets" {
			t.Errorf("unexpected finding %+v", f)
		}
		got = append(got, f.File)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) || res.Blocking != len(want) {
		t.Fatalf("status %s, %d blocking, findings in %v, want %v", res.Status, res.Blocking, got, want)
	}
}

func remove(t *testing.T, dir, rel string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(dir, rel)); err != nil {
		t.Fatal(err)
	}
}

func TestStagedSecretIsFoundWhateverTheWorkingTreeHolds(t *testing.T) {
	t.Parallel()
	const stageLeak = "echo PLANTED > leak.txt; git add -A; "
	for name, tc := range map[string]struct {
		change string // shell commands
		want   []string
	}{
		"unchanged":                  {stageLeak, []string{leakFile}},
		"cleaned":                    {stageLeak + "echo ok > leak.txt", []string{leakFile}},
		"deleted":                    {stageLeak + "rm leak.txt", []string{leakFile}},
		"moved":                      {stageLeak + "mkdir a; mv leak.txt a/", []string{leakFile}}, // the copy is not in the commit
		"replaced by a directory":    {stageLeak + "rm leak.txt; mkdir leak.txt; echo ok > leak.txt/x", []string{leakFile}},
		"tracked file partly staged": {"echo PLANTED >> note.md; git add -A; echo ok > note.md", []string{noteFile}},
		"renamed in the index":       {"git mv note.md 'new name.md'; echo PLANTED > 'new name.md'; git add -A; rm 'new name.md'", []string{"new name.md"}},
		"text of a link":             {"ln -s PLANTED link; git add -A", []string{"link"}},
		"clean, then deleted":        {"echo ok2 > note.md; git add -A; rm note.md", nil},
		"removed from the index":     {"git rm -q note.md", nil},
		"nothing staged, tree dirty": {"echo PLANTED > note.md", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
			sh(t, dir, "sh", "-ec", tc.change)
			bin, _ := fakeGitleaks(t)
			r := secretsRunner(inst, bin)
			wantStaged(t, r, tc.want...)
			wantStaged(t, r, tc.want...) // also when the tree's result is cached
			r.NoCache = true
			wantStaged(t, r, tc.want...)
		})
	}
}

// Content the tree scan found clean is not scanned a second time.
func TestStagedScanSkipsWhatTheTreeScanCovered(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
	bin, log := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	testutil.WriteFile(t, dir, noteFile, "edited")
	sh(t, dir, "git", "add", "-A")
	wantStaged(t, r)
	lastScan(t, log, 1, ".gitignore note.md")
	testutil.WriteFile(t, dir, noteFile, "edited again")
	wantStaged(t, r)
	lastScan(t, log, 3, noteFile) // the tree's copy, then the staged one
	// Another stage does not look at the index.
	testutil.WriteFile(t, dir, noteFile, leak)
	sh(t, dir, "git", "add", "-A")
	testutil.WriteFile(t, dir, noteFile, "clean")
	r.Cfg.Gates[0].Stages = []string{StageCI}
	rep, err := r.Run(t.Context(), Request{Stage: StageCI, Files: []string{noteFile}})
	if err != nil || rep.Blocked() {
		t.Fatalf("ci: %v %+v", err, rep)
	}
}

// subfolder makes an instance whose root lies below the top of its
// repository, and returns the top.
func subfolder(t *testing.T) (r *Runner, top string) {
	t.Helper()
	top = t.TempDir()
	for rel, text := range map[string]string{
		"sub/.strata/config.toml": "", "sub/" + noteFile: "ok", noteFile: "ok",
		"sub/.gitignore":        scaffold.LocalIgnores(config.Default().Paths),
		"sub/" + gitleaksConfig: scaffold.GitleaksHeader + scaffold.GitleaksAllowlist(config.Default().Paths),
	} {
		testutil.WriteFile(t, top, rel, text)
	}
	sh(t, top, "git", "init", "-q")
	sh(t, top, "git", "add", "-A")
	sh(t, top, "git", "commit", "-q", "-m", "init")
	inst, err := config.Open(filepath.Join(top, "sub"), "")
	if err != nil {
		t.Fatal(err)
	}
	bin, _ := fakeGitleaks(t)
	return secretsRunner(inst, bin), top
}

func TestStagedScanBelowTheRepositoryTop(t *testing.T) {
	t.Parallel()
	r, top := subfolder(t)
	testutil.WriteFile(t, top, "sub/"+leakFile, leak)
	testutil.WriteFile(t, top, leakFile, leak) // outside the Strata root
	sh(t, top, "git", "add", "-A")
	wantStaged(t, r, leakFile)
	remove(t, top, "sub/"+leakFile)
	wantStaged(t, r, leakFile)
}

// A hook in a linked worktree has GIT_DIR, and no GIT_WORK_TREE.
func TestStagedScanInWorktreeHook(t *testing.T) {
	r, top := subfolder(t)
	wt := filepath.Join(t.TempDir(), "wt")
	sh(t, top, "git", "worktree", "add", "-q", wt)
	inst, err := config.Open(filepath.Join(wt, "sub"), "")
	if err != nil {
		t.Fatal(err)
	}
	r.Inst = inst
	testutil.WriteFile(t, wt, "sub/"+leakFile, leak)
	sh(t, wt, "git", "add", "-A")
	remove(t, wt, "sub/"+leakFile)
	gitDir, err := exec.CommandContext(t.Context(), "git", "-C", wt, "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", strings.TrimSpace(string(gitDir)))
	wantStaged(t, r, leakFile)
}

func TestStagedScanFailsClosed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ hook, blob, want string }{
		"file not read": {hook: `skip=1; echo '10:54PM WRN skipping file: permission denied path=x' >&2`, want: "permission denied"},
		"copy gone":     {hook: `after() { rm -f note.md; }`, want: "vanished"},
		"blob missing":  {blob: strings.Repeat("1", 40), want: "missing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
			bin, log := fakeGitleaks(t)
			testutil.WriteFile(t, dir, noteFile, "staged")
			sh(t, dir, "git", "add", "-A")
			if tc.blob != "" {
				sh(t, dir, "git", "update-index", "--cacheinfo", "100644,"+tc.blob+","+noteFile)
			}
			remove(t, dir, noteFile) // so that only the staged content is scanned
			if tc.hook != "" {
				misbehave(t, log, tc.hook)
			}
			res := stagedRun(t, secretsRunner(inst, bin))
			if res.Status != StatusError || res.Blocking != 1 || !strings.Contains(res.Findings[0].Message, tc.want) {
				t.Fatalf("result %+v, want a blocking error with %q", res, tc.want)
			}
		})
	}
}

// A baselined secret stays accepted when its line moved in the working tree,
// and does not cover another one staged in its place.
func TestStagedScanBaseline(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "old " + leak})
	bin, _ := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	r.Cfg.Gates[0].Baseline = "baseline.json"
	b := Baseline{Gate: "secrets"}
	f := finding.Finding{Rule: "fake", File: noteFile, Line: 1}
	b.Entries = []BaselineEntry{{Rule: f.Rule, File: f.File, Fingerprint: NewFingerprinter(dir).Of(&f)}}
	if err := b.Save(filepath.Join(dir, "baseline.json")); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, noteFile, "old "+leak+"\nmore")
	sh(t, dir, "git", "add", "-A")
	testutil.WriteFile(t, dir, noteFile, "first\nold "+leak)
	remove(t, dir, noteFile)
	wantStaged(t, r)
	testutil.WriteFile(t, dir, noteFile, "new "+leak)
	sh(t, dir, "git", "add", "-A")
	testutil.WriteFile(t, dir, noteFile, "old "+leak)
	wantStaged(t, r, noteFile)
}

func TestMirroredArgv(t *testing.T) {
	base := t.TempDir()
	testutil.WriteFile(t, base, gitleaksConfig, "")
	own := filepath.Join(base, gitleaksConfig)
	tail := []string{"--gitleaks-ignore-path", base, "--config", own, "--log-level", "warn"}
	for name, tc := range map[string]struct{ args, want []string }{
		"defaults":      {[]string{"--redact"}, slices.Concat([]string{"--redact"}, tail)},
		"named config":  {[]string{"-c", "a.toml", "--redact"}, []string{"-c", filepath.Join(base, "a.toml"), "--redact", "--gitleaks-ignore-path", base, "--log-level", "warn"}},
		"inline paths":  {[]string{"--config=/x.toml", "--baseline-path=b.json", "-i", "ig"}, []string{"--config", "/x.toml", "--baseline-path", filepath.Join(base, "b.json"), "-i", filepath.Join(base, "ig"), "--log-level", "warn"}},
		"unknown flags": {[]string{"--max-decode-depth", "3"}, slices.Concat([]string{"--max-decode-depth", "3"}, tail)},
	} {
		got, _ := mirroredArgv(append([]string{gitleaksTool, "dir", "."}, tc.args...), base)
		if !slices.Equal(got[3:], tc.want) {
			t.Errorf("%s: %q, want %q", name, got[3:], tc.want)
		}
	}
	if got, _ := mirroredArgv([]string{"bin/gitleaks", "dir", "."}, base); got[0] != filepath.Join(base, "bin", "gitleaks") {
		t.Errorf("tool = %s", got[0])
	}
	t.Setenv("GITLEAKS_CONFIG", "env.toml")
	if _, conf := mirroredArgv([]string{gitleaksTool, "dir", "."}, base); conf != filepath.Join(base, "env.toml") {
		t.Errorf("config from the environment = %s", conf)
	}
}

// The repository's rules hold for the staged content, also when they extend
// another file and when the gate runs in a workdir.
func TestStagedScanRealGitleaks(t *testing.T) {
	t.Parallel()
	bin, err := exec.LookPath(gitleaksTool)
	if err != nil {
		t.Skip("gitleaks not installed")
	}
	key := "token = ghp_" + "a8Kq2ZxW9bLm4RtY7uVn" + "3CpD6sEf1GhJ5iQo"
	managed := scaffold.GitleaksAllowlist(config.Default().Paths)
	allow := "[[allowlists]]\npaths = ['''^ok/''']\n"
	for name, tc := range map[string]struct {
		files   map[string]string
		workdir string
		want    []string
	}{
		"own config":      {files: map[string]string{gitleaksConfig: scaffold.GitleaksHeader + managed + allow}, want: []string{"a/" + leakFile, leakFile}},
		"no config":       {want: []string{"a/" + leakFile, leakFile, "ok/" + leakFile}},
		"extended config": {files: map[string]string{gitleaksConfig: "[extend]\npath = \"conf/base.toml\"\n" + managed, "conf/base.toml": scaffold.GitleaksHeader + allow}, want: []string{"a/" + leakFile, leakFile}},
		"ignore file":     {files: map[string]string{gitleaksIgnore: leakFile + ":github-pat:1\nnot valid\n"}, want: []string{"a/" + leakFile, "ok/" + leakFile}},
		"workdir":         {workdir: "a", want: []string{"a/" + leakFile}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{noteFile: "ok", "a/" + noteFile: "ok"}
			for k, v := range tc.files {
				files[k] = v
			}
			inst, dir := repo(t, files)
			for _, p := range []string{leakFile, "a/" + leakFile, "ok/" + leakFile} {
				testutil.WriteFile(t, dir, p, key)
			}
			sh(t, dir, "git", "add", "-A")
			for _, p := range []string{leakFile, "a/" + leakFile, "ok/" + leakFile} {
				remove(t, dir, p)
			}
			r := secretsRunner(inst, bin)
			r.Cfg.Gates[0].Workdir = tc.workdir
			got := []string{}
			for _, f := range stagedRun(t, r).Findings {
				got = append(got, f.File)
				if f.Rule != "github-pat" {
					t.Errorf("finding %+v", f)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("findings in %v, want %v", got, tc.want)
			}
		})
	}
}
