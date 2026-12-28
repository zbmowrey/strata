package gates

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/scaffold"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const leakFile = "leak.txt"

// stagedRun runs the commit stage as `strata check --staged` does.
func stagedRun(t *testing.T, r *Runner) GateResult {
	t.Helper()
	r.tmp = t.TempDir()
	files, err := Files(t.Context(), r.Inst.Root, SelectStaged, nil)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := r.Run(t.Context(), Request{Stage: StageCommit, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(r.tmp); len(left) > 0 {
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

func text(t *testing.T, p string) string {
	t.Helper()
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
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
		"behind a replacement":       {stageLeak + "rm leak.txt; git replace $(git rev-parse :leak.txt) $(git rev-parse :note.md)", []string{leakFile}},
		"submodule":                  {"git update-index --add --cacheinfo 160000,$(git rev-parse HEAD),sm", nil},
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

func TestMirroredRun(t *testing.T) {
	base := t.TempDir()
	at := func(p string) string { return filepath.Join(base, p) }
	testutil.WriteFile(t, base, gitleaksConfig, "")
	end := []string{"--gitleaks-ignore-path", base, "--log-level", "warn"}
	for name, tc := range map[string]struct {
		args, want []string
		conf       string
		own        []string
	}{
		"defaults":       {[]string{"--redact"}, slices.Concat([]string{"--redact"}, end), at(gitleaksConfig), []string{at(gitleaksConfig)}},
		"named config":   {[]string{"-c", "a.toml", "--redact"}, slices.Concat([]string{"-c", at("a.toml"), "--redact"}, end), at("a.toml"), []string{at("a.toml")}},
		"attached value": {[]string{"-ca.toml", "-v", "-b=b.json"}, slices.Concat([]string{"-c", at("a.toml"), "-v", "-b", at("b.json")}, end), at("a.toml"), []string{at("a.toml"), at("b.json")}},
		"inline paths":   {[]string{"--config=/x.toml", "--baseline-path=b.json", "-i", "ig"}, []string{"--config", "/x.toml", "--baseline-path", at("b.json"), "-i", at("ig"), "--log-level", "warn"}, "/x.toml", []string{"/x.toml", at("b.json")}},
		"unknown flags":  {[]string{"--max-decode-depth", "3"}, slices.Concat([]string{"--max-decode-depth", "3"}, end), at(gitleaksConfig), []string{at(gitleaksConfig)}},
	} {
		got := mirroredRun(append([]string{gitleaksTool, "dir", "."}, tc.args...), base)
		if !slices.Equal(got.argv[3:], tc.want) || got.conf != tc.conf {
			t.Errorf("%s: %q, config %s; want %q, %s", name, got.argv[3:], got.conf, tc.want, tc.conf)
		}
		if own := sortedKeys(got.own); !slices.Equal(own, slices.Sorted(slices.Values(tc.own))) {
			t.Errorf("%s: own files %q, want %q", name, own, tc.own)
		}
	}
	if got := mirroredRun([]string{"bin/gitleaks", "dir", "."}, base); got.argv[0] != at("bin/gitleaks") {
		t.Errorf("tool = %s", got.argv[0])
	}
	t.Setenv("GITLEAKS_CONFIG", "env.toml")
	if got := mirroredRun([]string{gitleaksTool, "dir", "."}, base); got.conf != at("env.toml") {
		t.Errorf("config from the environment = %s", got.conf)
	}
}

func TestUnread(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]bool{
		"9:15PM WRN skipping file: permission denied path=x":                                  true,
		"9:15PM WRN skipping error=\"open x: too many open files\" path=x":                    true,
		"9:15PM ERR could not copy archive file path=x":                                       true,
		"9:15PM ERR failed scan directory error=\"x\"":                                        true,
		"9:15PM ERR error=\"could not read file: x\" path=x":                                  true,
		"9:15PM WRN skipping archive: exceeds max archive depth path=x":                       false,
		"9:15PM WRN partial scan completed in 1s":                                             true,
		"9:15PM WRN skipping file: too large max_size=1MB, size=2MB path=x":                   false,
		"9:15PM WRN Invalid .gitleaksignore entry fingerprint=\"skipping path=x\"":            false,
		"9:15PM WRN Disabled rule doesn't exist in extended config. rule-id=no-such-rule":     false,
		"9:15PM WRN config requires a newer Gitleaks version... config path=x current=8.30.1": false,
		"9:15PM WRN leaks found: 2":                                                           false,
	} {
		if got := unread([]byte("9:15PM INF ok\n"+line+"\n")) != ""; got != want {
			t.Errorf("unread(%q) = %v, want %v", line, got, want)
		}
	}
}

// Names that a file system takes for the same one are never merged: a file
// would be judged under the other's path, or replace it.
func TestMirrorKeepsNamesApart(t *testing.T) {
	t.Parallel()
	m, err := (&Runner{tmp: t.TempDir()}).newMirror()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.add("Dir/a", []byte("1")); err != nil {
		t.Fatal(err)
	}
	// Stand in for a directory and a file whose names differ only in case.
	testutil.WriteFile(t, m.tree.Name(), "dir2/x", "")
	for _, rel := range []string{"dir2/b", "dir2/x", "Dir/a"} {
		if err := m.add(rel, []byte("2")); !errors.Is(err, os.ErrExist) {
			t.Errorf("add %s: %v, want a clash", rel, err)
		}
	}
	// A path the system takes only relative to a directory.
	if err := m.add(strings.Repeat(strings.Repeat("d", 199)+"/", 5)+"f", []byte("3")); err != nil {
		t.Error(err)
	}
	if len(m.given) != 2 || !m.intact() {
		t.Errorf("given = %+v", m.given)
	}
	m.remove()
	if _, err := os.Stat(m.dir); !os.IsNotExist(err) {
		t.Errorf("mirror left behind: %v", err)
	}
}

// A clash gets a round of its own, whatever the file system does with case.
func TestStagedScanNamesDifferingInCase(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
	sh(t, dir, "sh", "-ec", `ok=$(echo fine | git hash-object -w --stdin); bad=$(echo PLANTED | git hash-object -w --stdin)
git update-index --add --cacheinfo 100644,$ok,K.txt --cacheinfo 100644,$bad,k.txt --cacheinfo 100644,$ok,Dir/a --cacheinfo 100644,$bad,dir/b`)
	bin, _ := fakeGitleaks(t)
	wantStaged(t, secretsRunner(inst, bin), "dir/b", "k.txt")
}

func TestStagedScanUsesBothIgnoreFiles(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{
		gitleaksIgnore: "default-ignore",
		"extra.ignore": "explicit-ignore",
		noteFile:       "clean",
	})
	testutil.WriteFile(t, dir, noteFile, "staged")
	sh(t, dir, "git", "add", "--", noteFile)
	remove(t, dir, noteFile)

	// Like gitleaks, look for the default file in the scan directory as
	// well as the file named by the flag.
	bin := tool(t, gitleaksTool, `set -eu
if [ -f note.md ]; then
  test "$(cat .gitleaksignore)" = default-ignore
  while [ "$#" -gt 0 ] && [ "$1" != --gitleaks-ignore-path ]; do shift; done
  test "$#" -ge 2
  test "$(cat "$2")" = explicit-ignore
  echo '[{"RuleID":"fake","File":"note.md","StartLine":1}]'
else
  echo '[]'
fi`)
	wantStaged(t, secretsRunner(inst, bin, "--gitleaks-ignore-path", "extra.ignore"), noteFile)
}

func TestStagedScanMakesRelativeTempDirAbsolute(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("TMPDIR", "relative")
	if err := os.Mkdir("relative", 0o700); err != nil {
		t.Fatal(err)
	}

	m, err := (&Runner{}).newMirror()
	if err != nil {
		t.Fatal(err)
	}
	defer m.remove()
	if !filepath.IsAbs(m.dir) || !filepath.IsAbs(m.tree.Name()) {
		t.Fatalf("mirror paths %q and %q should both be absolute", m.dir, m.tree.Name())
	}
}

func TestStagedScanDoesNotRestoreDeletedDefaultConfig(t *testing.T) {
	t.Setenv("GITLEAKS_CONFIG", "")
	t.Setenv("GITLEAKS_CONFIG_TOML", "")
	inst, dir := secretsRepo(t, map[string]string{noteFile: "clean"})
	testutil.WriteFile(t, dir, gitleaksConfig, "staged rules")
	testutil.WriteFile(t, dir, noteFile, "staged")
	sh(t, dir, "git", "add", "--", gitleaksConfig, noteFile)
	remove(t, dir, gitleaksConfig)
	remove(t, dir, noteFile)

	bin := tool(t, gitleaksTool, `set -eu
test ! -e .gitleaks.toml
if [ -f note.md ]; then
  echo '[{"RuleID":"fake","File":"note.md","StartLine":1}]'
else
  echo '[]'
fi`)
	wantStaged(t, secretsRunner(inst, bin), noteFile)
}

func TestStagedScanRemovesOldCopies(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	for name, age := range map[string]time.Duration{"old": 2 * staleMirror, "new": 0} {
		testutil.WriteFile(t, tmp, stagedPrefix+name+"/tree/x", leak)
		at := time.Now().Add(-age)
		if err := os.Chtimes(filepath.Join(tmp, stagedPrefix+name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := (&Runner{tmp: tmp}).newMirror(); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(tmp, stagedPrefix+"*"))
	if len(left) != 2 || slices.Contains(left, filepath.Join(tmp, stagedPrefix+"old")) {
		t.Errorf("left %v, want the new one and the one just made", left)
	}
}

func TestHoldInterruptsReraisesLateSignal(t *testing.T) {
	t.Parallel()
	const child = "STRATA_TEST_LATE_SIGNAL"
	if os.Getenv(child) == "1" {
		runWithLateSignal(t)
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHoldInterruptsReraisesLateSignal$")
	cmd.Env = append(os.Environ(), child+"=1")
	out, err := cmd.CombinedOutput()
	if !endedByHangup(err) {
		t.Fatalf("child exited with %v, want SIGHUP\n%s", err, out)
	}
}

func endedByHangup(err error) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	status, ok := exit.Sys().(syscall.WaitStatus)
	return ok && status.Signal() == syscall.SIGHUP
}

func runWithLateSignal(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	held, resume := holdInterrupts(ctx)
	// The first signal ends the scan. Waiting for cancellation ensures
	// that the holder took it before a second signal is sent.
	p, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	<-held.Done()
	if ctx.Err() != nil {
		t.Fatal("first signal did not cancel the scan")
	}

	// Observe delivery before resuming. Stop synchronizes with dispatch,
	// so the holder also has the late SIGHUP queued by then.
	late := make(chan os.Signal, 1)
	signal.Notify(late, syscall.SIGHUP)
	if err := p.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case <-late:
	case <-ctx.Done():
		t.Fatal("late signal was not delivered")
	}
	signal.Stop(late)
	resume()
	<-ctx.Done()
	t.Fatal("resuming did not re-raise the queued signal")
}

// A signal still ends the process, but only once the copies are gone; one
// that the process was started to ignore stays ignored.
func TestStagedScanInterrupted(t *testing.T) {
	t.Parallel()
	const env = "STRATA_TEST_INTERRUPT"
	if mode := os.Getenv(env); mode != "" {
		runInterruptedScan(t, mode == "ignored")
		return
	}
	for name, ignored := range map[string]bool{"signal": false, "ignored signal": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
			sh(t, dir, "sh", "-ec", "echo staged > note.md; git add -A; rm note.md")
			flags := t.TempDir()
			tmp := filepath.Join(flags, "tmp")
			if err := errors.Join(os.Mkdir(tmp, 0o700), os.Symlink(dir, filepath.Join(flags, "root"))); err != nil {
				t.Fatal(err)
			}
			bin := tool(t, gitleaksTool, "[ \"$1\" = version ] && { echo v1; exit; }; cd '"+flags+"'; : > held; for i in $(seq 200); do [ -f go ] && break; sleep 0.05; done; echo '[]'")
			argv := []string{os.Args[0], "-test.run=^TestStagedScanInterrupted$"}
			mode := "signal"
			if ignored {
				mode = "ignored"
				argv = append([]string{"nohup"}, argv...)
			}
			cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
			cmd.Env = append(os.Environ(), env+"="+mode, "TMPDIR="+tmp, "PATH="+filepath.Dir(bin)+string(filepath.ListSeparator)+os.Getenv("PATH"))
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			for range 200 {
				if _, err := os.Stat(filepath.Join(flags, "held")); err == nil {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			if _, err := os.Stat(filepath.Join(flags, "held")); err != nil {
				_ = cmd.Process.Kill()
				waitErr := cmd.Wait()
				t.Fatalf("scan did not reach the hold point: %v, child exited with %v\n%s", err, waitErr, out.String())
			}
			if during, err := filepath.Glob(filepath.Join(tmp, stagedPrefix+"*")); err != nil || len(during) != 1 {
				t.Errorf("copies during the scan: %v", during)
			}
			if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
				t.Fatal(err)
			}
			if ignored {
				testutil.WriteFile(t, flags, "go", "")
			}
			err := cmd.Wait()
			if left, err := filepath.Glob(filepath.Join(tmp, stagedPrefix+"*")); err != nil || len(left) != 0 {
				t.Errorf("copies left: %v", left)
			}
			if endedByHangup(err) == ignored || (ignored && err != nil) {
				t.Errorf("process ended with %v\n%s", err, out.String())
			}
		})
	}
}

func runInterruptedScan(t *testing.T, ignored bool) {
	t.Helper()
	inst, err := config.Open(filepath.Join(filepath.Dir(os.TempDir()), "root"), "")
	if err != nil {
		t.Fatal(err)
	}
	if ignored {
		_, resume := holdInterrupts(t.Context())
		ignored := signal.Ignored(syscall.SIGHUP)
		resume()
		if !ignored {
			t.Fatal("the scan must leave an inherited ignored SIGHUP ignored")
		}
	}
	rep, err := secretsRunner(inst, gitleaksTool).Run(t.Context(), Request{Stage: StageCommit})
	if err != nil || rep.Blocked() {
		if ignored {
			t.Fatalf("the ignored signal interrupted the scan: %v, report %+v", err, rep)
		}
		time.Sleep(time.Minute) // the signal is on its way
	}
}

// A gate that runs per module keeps to the tree: each module has its rules.
func TestStagedScanLeavesModuleGatesAlone(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok", "m/go.mod": "module m", "m/a.txt": "ok"})
	bin, _ := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	r.Cfg.Gates[0].Module = "go.mod"
	sh(t, dir, "sh", "-ec", "echo PLANTED > leak.txt; git add -A; rm leak.txt")
	wantStaged(t, r)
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
		"own config":                     {files: map[string]string{gitleaksConfig: scaffold.GitleaksHeader + managed + allow}, want: []string{"a/" + leakFile, leakFile}},
		"no config":                      {want: []string{"a/" + leakFile, leakFile, "ok/" + leakFile}},
		"extended config":                {files: map[string]string{gitleaksConfig: "[extend]\npath = \"conf/base.toml\"\n" + managed, "conf/base.toml": scaffold.GitleaksHeader + allow}, want: []string{"a/" + leakFile, leakFile}},
		"extended config above the root": {files: map[string]string{gitleaksConfig: "[Extend]\nPath = \"../${root}/conf/base.toml\"\n" + managed, "conf/base.toml": "[extend]\npath = \"conf/more.toml\"\n", "conf/more.toml": "[[rules]]\nid = \"github-pat\"\nregex = '''ghp_[0-9a-zA-Z]{36}'''\n" + allow}, want: []string{"a/" + leakFile, leakFile}},
		"config warning":                 {files: map[string]string{gitleaksConfig: "minVersion = \"99.0.0\"\n[extend]\nuseDefault = true\ndisabledRules = [\"no-such-rule\"]\n" + managed + allow}, want: []string{"a/" + leakFile, leakFile}},
		"own rules, token in the config": {files: map[string]string{gitleaksConfig: "# " + key + "\n[[rules]]\nid = \"github-pat\"\nregex = '''ghp_[0-9a-zA-Z]{36}'''\n" + allow}, want: []string{"a/" + leakFile, leakFile}},
		"ignore file":                    {files: map[string]string{gitleaksIgnore: leakFile + ":github-pat:1\nnot valid\n"}, want: []string{"a/" + leakFile, "ok/" + leakFile}},
		"workdir":                        {workdir: "a", want: []string{"a/" + leakFile}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{noteFile: "ok", "a/" + noteFile: "ok"}
			for k, v := range tc.files {
				files[k] = v
			}
			inst, dir := repo(t, files)
			if conf := files[gitleaksConfig]; strings.Contains(conf, "${root}") {
				testutil.WriteFile(t, dir, gitleaksConfig, strings.ReplaceAll(conf, "${root}", filepath.Base(dir)))
			}
			for _, p := range []string{leakFile, "a/" + leakFile, "ok/" + leakFile} {
				testutil.WriteFile(t, dir, p, key)
			}
			if tc.files[gitleaksConfig] != "" { // stage the config too
				testutil.WriteFile(t, dir, gitleaksConfig, text(t, filepath.Join(dir, gitleaksConfig))+"\n")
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

// Relative paths in the rules start at the real directory, as for gitleaks:
// in a config from the environment, and below a link to the repository.
func TestStagedScanRelativeRules(t *testing.T) {
	bin, err := exec.LookPath(gitleaksTool)
	if err != nil {
		t.Skip("gitleaks not installed")
	}
	t.Setenv("GITLEAKS_CONFIG_TOML", "")
	_, dir := repo(t, map[string]string{noteFile: "ok"})
	testutil.WriteFile(t, filepath.Dir(dir), "base.toml", scaffold.GitleaksHeader+"[[allowlists]]\npaths = ['''^ok/''']\n")
	key := "token = ghp_" + "a8Kq2ZxW9bLm4RtY7uVn" + "3CpD6sEf1GhJ5iQo"
	testutil.WriteFile(t, dir, "ok/"+leakFile, key)
	testutil.WriteFile(t, dir, leakFile, key)
	sh(t, dir, "git", "add", "-A")
	remove(t, dir, "ok")
	remove(t, dir, leakFile)
	link := filepath.Join(t.TempDir(), "deep", "link")
	testutil.WriteFile(t, filepath.Dir(link), "x", "")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	for _, root := range []string{dir, link} {
		inst, err := config.Open(root, "")
		if err != nil {
			t.Fatal(err)
		}
		inst.Root = root
		wantOne := func(r *Runner) {
			t.Helper()
			if fs := stagedRun(t, r).Findings; len(fs) != 1 || fs[0].File != leakFile || fs[0].Rule != "github-pat" {
				t.Errorf("%s: findings %+v, want one in %s", root, fs, leakFile)
			}
		}
		t.Setenv("GITLEAKS_CONFIG_TOML", "[extend]\npath = \"../base.toml\"\n")
		wantOne(secretsRunner(inst, bin))
		t.Setenv("GITLEAKS_CONFIG_TOML", "")
		wantOne(secretsRunner(inst, bin, "-c../base.toml"))
	}
}
