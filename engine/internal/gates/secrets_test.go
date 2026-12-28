package gates

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/finding"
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
	return tool(t, gitleaksTool, `if [ "$1" = version ]; then
  if [ -f '`+log+`.version' ]; then cat '`+log+`.version'; else echo v1; fi
  exit 0
fi
conf=.gitleaks.toml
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
	b, err := os.ReadFile(log)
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

// A size limit is a batch boundary, even when just one file exceeds it.
func TestSecretsScanLargeMiss(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok", "unchanged": "ok"})
	bin, log := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	wantLeaks(t, r)
	p := filepath.Join(dir, "ignored.txt")
	testutil.WriteFile(t, dir, "ignored.txt", "ok")
	if err := os.Truncate(p, maxMirrorBytes+1); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, noteFile, leak)
	wantLeaks(t, r, noteFile)
	got := scans(t, log)
	if len(got) != 3 {
		t.Fatalf("expected two batches after warmup, got %q", got)
	}
	slices.Sort(got[1:])
	if !slices.Equal(got[1:], []string{"ignored.txt", noteFile}) {
		t.Fatalf("unexpected batch inputs %q", got[1:])
	}
	if err := os.Chtimes(p, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, noteFile, "fixed")
	wantLeaks(t, r)
	lastScan(t, log, 4, noteFile)
}

// A file rewritten between its hash and its copy is judged by the copy: the
// old bytes and the old stat must not end up in the record.
func TestSecretsScanCopyChangedSinceHash(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
	bin, _ := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	g := &r.Cfg.Gates[0]
	s, ok := r.newSecretScan(t.Context(), g, Argv(g.Cmd, []string{"."}))
	if !ok {
		t.Fatal("expected incremental scan")
	}
	old, err := hashFileAt(dir, noteFile, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, noteFile, leak)
	now, err := hashFileAt(dir, noteFile, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	mirror, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mirror.Close() }()
	f, err := s.copyFile(mirror, scanned{rel: noteFile, stat: newDigest("stat", "before"), content: old})
	if err != nil {
		t.Fatal(err)
	}
	if f.content != now || f.stat != (digest{}) {
		t.Fatal("the copy is recorded under the bytes or the stat from before the change")
	}
	if got := text(t, filepath.Join(mirror.Name(), noteFile)); got != leak {
		t.Fatalf("copy = %q", got)
	}
}

// A file that this user may not read must not cost a whole scan on every
// run: one that times out would hide what the incremental scan finds.
func TestSecretsScanUnreadableFile(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
	bin, log := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	wantLeaks(t, r)
	p := filepath.Join(dir, "ignored.txt")
	testutil.WriteFile(t, dir, "ignored.txt", leak)
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, noteFile, leak)
	wantLeaks(t, r, noteFile)
	lastScan(t, log, 2, noteFile)
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	wantLeaks(t, r, "ignored.txt", noteFile)
}

// A file that could not be opened at first but can be before the run ends
// was there for a whole scan to read.
func TestSecretsScanMissedFileComesBack(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
	bin, log := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	wantLeaks(t, r)
	p := filepath.Join(dir, "ignored.txt")
	testutil.WriteFile(t, dir, "ignored.txt", leak)
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, noteFile, "edited")
	misbehave(t, log, "chmod 600 '"+p+"'")
	wantLeaks(t, r, "ignored.txt")
	lastScan(t, log, 3, ".gitignore ignored.txt note.md")
}

// What one batch reports stands, whatever becomes of the rest of the run.
func TestSecretsScanKeepsFindings(t *testing.T) {
	t.Parallel()
	const report = `[{"RuleID":"fake","File":"note.md","StartLine":1}]`
	for name, tc := range map[string]struct{ batch, whole, status string }{
		"whole scan after it fails": {batch: "echo '10:54PM WRN odd' >&2; echo '" + report + "'", whole: "exit 3", status: StatusError},
		"batch before it times out": {batch: "[ -f ignored.txt ] && exec sleep 30; echo '" + report + "'", whole: "exit 3", status: StatusTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
			warm := filepath.Join(t.TempDir(), "warm")
			bin := tool(t, gitleaksTool, "[ \"$1\" = version ] && { echo v1; exit; }\n[ -f '"+warm+"' ] || { : > '"+warm+"'; echo '[]'; exit; }\ncase $PWD in *"+mirrorPrefix+"*) "+tc.batch+";; *) "+tc.whole+";; esac")
			r := secretsRunner(inst, bin)
			wantLeaks(t, r)
			r.Cfg.Gates[0].Timeout = "3s"
			testutil.WriteFile(t, dir, noteFile, leak)
			testutil.WriteFile(t, dir, "ignored.txt", "ok")
			if err := os.Truncate(filepath.Join(dir, "ignored.txt"), maxMirrorBytes+1); err != nil {
				t.Fatal(err)
			}
			rep, err := r.Run(t.Context(), Request{Stage: StageCommit, Files: []string{noteFile}})
			if err != nil {
				t.Fatal(err)
			}
			got := rep.Gates[0]
			if got.Status != tc.status || !slices.ContainsFunc(got.Findings, func(f finding.Finding) bool { return f.File == noteFile }) {
				t.Fatalf("status %s, findings %+v", got.Status, got.Findings)
			}
		})
	}
}

// A refusal outlives later scans that time out, until its file changes.
func TestSecretsScanRefusalOutlivesTimeout(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*Gate){
		"incremental": func(*Gate) {},
		"baseline":    func(g *Gate) { g.Baseline = "baseline.json" },
		"target last": func(g *Gate) { g.Cmd = append(append([]string{g.Cmd[0], g.Cmd[1]}, g.Cmd[3:]...), g.Cmd[2]) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inst, dir := secretsRepo(t, map[string]string{noteFile: leak})
			slow := filepath.Join(t.TempDir(), "slow")
			// The warning keeps every scan off the record, so each one is whole.
			bin := tool(t, gitleaksTool, "[ \"$1\" = version ] && { echo v1; exit; }\n[ -f '"+slow+"' ] && { echo more >> growing.log; exec sleep 30; }\necho '10:54PM WRN odd' >&2; grep -q PLANTED note.md && echo '[{\"RuleID\":\"fake\",\"File\":\"note.md\",\"StartLine\":1}]' || echo '[]'")
			r := secretsRunner(inst, bin)
			set(&r.Cfg.Gates[0])
			time.Sleep(2 * clockTick) // the note is older than the scan
			wantLeaks(t, r, noteFile)
			r.Cfg.Gates[0].Timeout = "2s"
			timesOut := func(blocking int) {
				t.Helper()
				if err := os.WriteFile(slow, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				rep, err := r.Run(t.Context(), Request{Stage: StageCommit, Files: []string{noteFile}})
				if err != nil {
					t.Fatal(err)
				}
				if got := rep.Gates[0]; got.Status != StatusTimeout || got.Blocking != blocking {
					t.Fatalf("status %s with %d blocking, want a timeout with %d", got.Status, got.Blocking, blocking)
				}
			}
			timesOut(1)
			timesOut(1)
			testutil.WriteFile(t, dir, noteFile, "fixed")
			timesOut(0)
			// A clean scan in between does not make the same content clean.
			remove(t, filepath.Dir(slow), filepath.Base(slow))
			wantLeaks(t, r)
			testutil.WriteFile(t, dir, noteFile, leak)
			// Nor does linking the same gitleaks again.
			if err := errors.Join(os.Rename(bin, bin+".real"), os.Symlink(bin+".real", bin)); err != nil {
				t.Fatal(err)
			}
			timesOut(1)
		})
	}
}

// A scan ends by the request's deadline when a known finding blocks anyway.
// Claude Code kills a slow Stop hook otherwise, and it reports nothing.
func TestSecretsScanDeadlineReportsKnown(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		note     string // what the file with the known finding holds now
		set      func(*Runner, *Request)
		blocking int
		limited  bool
	}{
		"known finding": {leak, func(*Runner, *Request) {}, 1, true},
		"fixed by now":  {"fixed", func(*Runner, *Request) {}, 0, false},
		"no deadline":   {leak, func(_ *Runner, q *Request) { q.Deadline = time.Time{} }, 1, false},
		// These do not block the session, so the scan must be free to find what does.
		"another session's": {leak, func(_ *Runner, q *Request) { q.NotYours = map[string]string{noteFile: "s2"} }, 1, false},
		"in the baseline":   {leak, func(r *Runner, _ *Request) { r.Cfg.Gates[0].Baseline = "baseline.json" }, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inst, dir := secretsRepo(t, map[string]string{noteFile: leak})
			slow := filepath.Join(t.TempDir(), "slow")
			bin := tool(t, gitleaksTool, "[ \"$1\" = version ] && { echo v1; exit; }\n[ -f '"+slow+"' ] && exec sleep 30\necho '10:54PM WRN odd' >&2; echo '[{\"RuleID\":\"fake\",\"File\":\"note.md\",\"StartLine\":1}]'")
			r := secretsRunner(inst, bin)
			time.Sleep(2 * clockTick)
			wantLeaks(t, r, noteFile)
			req := Request{Stage: StageCommit, Files: []string{noteFile}, Deadline: time.Now().Add(500 * time.Millisecond)}
			tc.set(r, &req)
			if name == "in the baseline" {
				if n, err := AcceptBaseline(t.Context(), inst, r.Cfg, "secrets", true); err != nil || n != 1 {
					t.Fatal(n, err)
				}
			}
			testutil.WriteFile(t, dir, noteFile, tc.note)
			if err := os.WriteFile(slow, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			r.Cfg.Gates[0].Timeout = "4s"
			begun := time.Now()
			rep, err := r.Run(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			got := rep.Gates[0]
			if got.Status != StatusTimeout || got.Blocking != tc.blocking {
				t.Fatalf("status %s with %d blocking, want a timeout with %d", got.Status, got.Blocking, tc.blocking)
			}
			if took := time.Since(begun); (took < 4*time.Second) != tc.limited {
				t.Fatalf("took %s, limited should be %v", took, tc.limited)
			}
			const note = "secrets: the secret scan stopped at its time limit, so this list may be incomplete"
			if out := Format(rep); strings.Contains(out, note) != (tc.blocking > 0) {
				t.Fatalf("report with %d blocking:\n%s", tc.blocking, out)
			}
		})
	}
}

// A secret removed while a scan reads it is not on record as the clean file's:
// once a scan has completed, one that times out does not refuse that file.
func TestSecretsScanSecretRemovedDuringScan(t *testing.T) {
	t.Parallel()
	for name, warn := range map[string]string{"recorded scans": "", "whole scans only": "echo '10:54PM WRN odd' >&2;"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inst, dir := secretsRepo(t, map[string]string{noteFile: leak})
			note, slow := filepath.Join(dir, noteFile), filepath.Join(t.TempDir(), "slow")
			bin := tool(t, gitleaksTool, "[ \"$1\" = version ] && { echo v1; exit; }\n[ -f '"+slow+"' ] && exec sleep 30\n"+warn+
				" if grep -q PLANTED note.md 2>/dev/null; then echo fixed > '"+note+"'; echo '[{\"RuleID\":\"fake\",\"File\":\"note.md\",\"StartLine\":1}]'; else echo '[]'; fi")
			r := secretsRunner(inst, bin)
			time.Sleep(2 * clockTick)
			wantLeaks(t, r, noteFile)
			timesOut := func(blocking int) {
				t.Helper()
				if err := os.WriteFile(slow, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				r.Cfg.Gates[0].Timeout = "2s"
				// Something new to scan, so that the scan starts at all.
				testutil.WriteFile(t, dir, "other.md", strings.Repeat("x", blocking+1))
				rep, err := r.Run(t.Context(), Request{Stage: StageCommit, Files: []string{noteFile}})
				if err != nil {
					t.Fatal(err)
				}
				if got := rep.Gates[0]; got.Status != StatusTimeout || got.Blocking != blocking {
					t.Fatalf("status %s with %d blocking, want a timeout with %d", got.Status, got.Blocking, blocking)
				}
				remove(t, filepath.Dir(slow), filepath.Base(slow))
				r.Cfg.Gates[0].Timeout = "60s"
			}
			timesOut(1) // no scan has read the file as it is now
			wantLeaks(t, r)
			timesOut(0)
		})
	}
}

// A completed scan settles an unsure finding only when the file was left alone:
// gitleaks may not have read one that was closed to it for a moment.
func TestSecretsScanTouchedFileStaysUnsure(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: leak})
	r := secretsRunner(inst, gitleaksTool)
	g := &r.Cfg.Gates[0]
	f := finding.Finding{File: noteFile, Rule: "fake"}
	rules := newDigest("rules", 1)
	before := map[string]found{}
	kept := []refusal{{Finding: f, Rules: rules, Content: r.foundIn(g, f, before).content, Unsure: true}}
	settle := func(start time.Time) int {
		return len(r.refusals(kept, rules, g, nil, pastScan{true, start, before}, map[string]found{}))
	}
	start := time.Now()
	time.Sleep(2 * clockTick)
	if err := os.Chmod(filepath.Join(dir, noteFile), 0o640); err != nil {
		t.Fatal(err)
	}
	if n := settle(start); n != 1 {
		t.Fatalf("%d kept after a scan during which the file was touched, want 1", n)
	}
	time.Sleep(2 * clockTick)
	if n := settle(time.Now()); n != 0 {
		t.Fatalf("%d kept after a scan that left the file alone, want 0", n)
	}
}

// A finding in a file that was rewritten during the scan stays bound to its
// content: a clean scan of other content does not settle it.
func TestSecretsScanRewrittenSecretStaysKnown(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: leak})
	slow := filepath.Join(t.TempDir(), "slow")
	bin := tool(t, gitleaksTool, "[ \"$1\" = version ] && { echo v1; exit; }\n[ -f '"+slow+"' ] && exec sleep 30\n"+
		"if grep -q PLANTED note.md 2>/dev/null; then touch '"+filepath.Join(dir, noteFile)+"'; echo '[{\"RuleID\":\"fake\",\"File\":\"note.md\",\"StartLine\":1}]'; else echo '[]'; fi")
	r := secretsRunner(inst, bin)
	wantLeaks(t, r, noteFile)
	testutil.WriteFile(t, dir, noteFile, "fixed")
	wantLeaks(t, r)
	testutil.WriteFile(t, dir, noteFile, leak)
	if err := os.WriteFile(slow, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r.Cfg.Gates[0].Timeout = "2s"
	rep, err := r.Run(t.Context(), Request{Stage: StageCommit, Files: []string{noteFile}})
	if err != nil {
		t.Fatal(err)
	}
	if got := rep.Gates[0]; got.Status != StatusTimeout || got.Blocking != 1 {
		t.Fatalf("status %s with %d blocking, want a timeout with 1", got.Status, got.Blocking)
	}
}

// gitleaks names a file relative to its workdir and inside its archive.
func TestSecretsContentOf(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "root", "sub/" + noteFile: "sub", "sub/a.zip": "zip", "sub/odd!name": "odd"})
	r := &Runner{Inst: inst}
	for file, want := range map[string]string{
		noteFile:                     "sub/" + noteFile,
		"a.zip!inner.txt":            "sub/a.zip",
		"a.zip!b.zip!inner.txt":      "sub/a.zip",
		"odd!name":                   "sub/odd!name",
		filepath.Join(dir, noteFile): noteFile,
		"gone.txt":                   "",
	} {
		var content digest
		if want != "" {
			var err error
			if content, err = hashFileAt(dir, want, io.Discard); err != nil {
				t.Fatal(err)
			}
		}
		if got := r.contentOf(&Gate{Workdir: "sub"}, file); got.content != content || got.gone != (want == "") {
			t.Errorf("%s: gone %t, want the content of %q", file, got.gone, want)
		}
	}
}

// A file that became a FIFO must not hang the check.
func TestSecretsScanFIFO(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sh(t, dir, "mkfifo", "pipe")
	if _, err := hashFileAt(dir, "pipe", io.Discard); !errors.Is(err, errNotRegular) {
		t.Fatalf("error %v, want %v", err, errNotRegular)
	}
}

// Without the default rules gitleaks reads .git, which the walk skips.
func TestSecretsScanRealGitDirectory(t *testing.T) {
	t.Parallel()
	bin, err := exec.LookPath(gitleaksTool)
	if err != nil {
		t.Skip("gitleaks not installed")
	}
	inst, dir := repo(t, map[string]string{noteFile: "ok", gitleaksConfig: scaffold.GitleaksAllowlist(config.Default().Paths) + fixtureRule})
	r, other := secretsRunner(inst, bin), secretsRunner(inst, bin)
	// The same scan with its target last is not one the engine splits.
	cmd := other.Cfg.Gates[0].Cmd
	other.Cfg.Gates[0].Cmd = append(append([]string{cmd[0], cmd[1]}, cmd[3:]...), cmd[2])
	wantLeaks(t, r)
	wantLeaks(t, other)
	testutil.WriteFile(t, dir, ".git/extra", "TEST_MARKER_123")
	for range 2 {
		wantLeaks(t, r, ".git/extra")
		wantLeaks(t, other, ".git/extra")
	}
	remove(t, dir, ".git/extra")
	wantLeaks(t, r)
}

func TestSecretsScanVersionAndRecord(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok"})
	bin, log := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	const whole = ".gitignore note.md"
	wantLeaks(t, r)
	// Change a wrapper's reported version without changing the wrapper.
	if err := os.WriteFile(log+".version", []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantLeaks(t, r)
	lastScan(t, log, 2, whole)

	// A replaced binary can retain its version, size and mtime.
	info, err := os.Stat(bin)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(text(t, bin), "echo v1", "echo v3", 1)
	if err := os.WriteFile(bin, []byte(updated), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(bin, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	wantLeaks(t, r)
	lastScan(t, log, 3, whole)

	g := &r.Cfg.Gates[0]
	s, ok := r.newSecretScan(t.Context(), g, Argv(g.Cmd, []string{"."}))
	if !ok {
		t.Fatal("expected incremental scan")
	}
	path := s.cachePath(s.store)
	if err := os.Truncate(path, 17); err != nil {
		t.Fatal(err)
	}
	wantLeaks(t, r)
	lastScan(t, log, 4, whole)

	// A well-formed extra clean entry must not suppress a new finding,
	// even in the staged path that reads the record independently.
	testutil.WriteFile(t, dir, noteFile, leak)
	sh(t, dir, "git", "add", noteFile)
	d, err := hashFileAt(dir, noteFile, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	c := s.readCleanFiles(dir)
	if c == nil {
		t.Fatal("missing repaired record")
	}
	c.add(digest{}, d)
	if err := os.WriteFile(path, c.encode(), 0o600); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, noteFile, "ok")
	req := Request{Stage: StageCommit, Files: []string{noteFile}}
	files, err := r.stagedFiles(t.Context(), g, req)
	if err != nil {
		t.Fatal(err)
	}
	r.tmp = t.TempDir()
	if _, fs := r.scanStaged(t.Context(), g, req, files); len(fs) != 1 || fs[0].File != noteFile {
		t.Fatal("forged entry suppressed staged finding")
	}
	sh(t, dir, "git", "restore", "--staged", noteFile)
	testutil.WriteFile(t, dir, noteFile, leak)
	wantLeaks(t, r, noteFile)
	lastScan(t, log, 6, whole)
}

// fixtureRule finds a marker that is not a token of any service.
const fixtureRule = "[[rules]]\nid = 'fixture'\nregex = '''TEST_MARKER_[0-9]+'''\n"

func TestSecretsScanRealParity(t *testing.T) {
	t.Parallel()
	bin, err := exec.LookPath(gitleaksTool)
	if err != nil {
		t.Skip("gitleaks not installed")
	}
	conf := scaffold.GitleaksHeader + scaffold.GitleaksAllowlist(config.Default().Paths) + fixtureRule
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok", gitleaksConfig: conf})
	r := secretsRunner(inst, bin)
	write := func(p string) { testutil.WriteFile(t, dir, p, "TEST_MARKER_123") }
	check := func(want ...string) {
		t.Helper()
		wantLeaks(t, r, want...)
		full := secretsRunner(inst, bin)
		full.NoCache = true
		wantLeaks(t, full, want...)
	}
	check()
	write("new.txt")
	check("new.txt")
	write(noteFile)
	check("new.txt", noteFile)
	sh(t, dir, "mv", "new.txt", "renamed.txt")
	check(noteFile, "renamed.txt")
	remove(t, dir, "renamed.txt")
	check(noteFile)
	write("ignored.txt")
	check("ignored.txt", noteFile)
	testutil.WriteFile(t, dir, gitleaksConfig, conf+"[[allowlists]]\npaths = ['''^ignored[.]txt$''']\n")
	check(noteFile)
	sh(t, dir, "git", "add", noteFile)
	testutil.WriteFile(t, dir, noteFile, "ok")
	for _, off := range []bool{false, true} {
		r.NoCache = off
		res := stagedRun(t, r)
		if res.Blocking != 1 || len(res.Findings) != 1 || res.Findings[0].File != noteFile || res.Findings[0].Rule != "fixture" {
			t.Fatalf("staged parity failed (no cache %t), status %s", off, res.Status)
		}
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
	// No other file changes. A generic whole-result hit would miss this.
	wantLeaks(t, r, "ignored.txt")
}

func TestSecretsScanRuleChangeRescansAll(t *testing.T) {
	t.Parallel()
	inst, dir := secretsRepo(t, map[string]string{noteFile: "ok", "old.txt": "ROTATED"})
	bin, log := fakeGitleaks(t)
	r := secretsRunner(inst, bin)
	wantLeaks(t, r)
	conf, err := os.ReadFile(filepath.Join(dir, gitleaksConfig))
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
	own := scaffold.GitleaksAllowlist(config.Default().Paths)
	block := scaffold.GitleaksHeader + own
	for name, tc := range map[string]struct {
		conf  string
		extra []string
		off   bool
	}{
		"unknown flag":  {conf: block, extra: []string{"--max-decode-depth", "2"}},
		"extended file": {conf: "[extend]\nuseDefault = true\npath = \"other.toml\"\n" + own},
		"own rules":     {conf: own},
		"dotted key":    {conf: "\"extend.path\" = \"other.toml\"\n" + block},
		"key case":      {conf: "[Extend]\nuseDefault = false\n" + block},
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
			// The whole-result cache is not used, also on an unchanged tree.
			wantLeaks(t, r, "ignored.txt")
			lastScan(t, log, 3, ".gitignore ignored.txt note.md")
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
	r := secretsRunner(other, bin)
	r.scanLock = wholeLock(inst)
	wantLeaks(t, r, "b.txt")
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
		"copy replaced":              {hook: func(_, _ string) string { return "printf 'changed' > ignored.txt" }},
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
	bin := tool(t, gitleaksTool, "[ \"$1\" = version ] || [ -f '"+once+"' ] || { : > '"+once+"'; ulimit -n 6; }\nexec '"+installed+"' \"$@\"")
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
	raw, err := exec.CommandContext(t.Context(), bin, "dir", dir, "--no-banner", "--redact", "--report-format", "json", "--report-path", "-", "--exit-code", "0").Output()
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
