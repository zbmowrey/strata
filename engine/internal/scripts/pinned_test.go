package scripts

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// pinnedFixture returns an instance whose normalize-csv script is pinned.
func pinnedFixture(t *testing.T) (*config.Instance, *Script) {
	t.Helper()
	dir := testutil.CopyFixture(t, "instance-basic")
	y := filepath.Join(dir, "scripts", "tooling", "normalize-csv", "script.yaml")
	b, err := os.ReadFile(y)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(y, append(b, "build: pinned\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	inst := openInst(t, dir)
	s, err := Find(inst, "normalize-csv")
	if err != nil || !s.Pinned() {
		t.Fatalf("fixture not pinned: %v", err)
	}
	return inst, s
}

// fakeBin is a runnable "binary" (a shell script) that prints tag.
func fakeBin(tag string) []byte { return []byte("#!/bin/sh\necho " + tag + "\n") }

// candidate writes a crew_candidate-shaped directory and returns it with the
// binary's sha256. mut edits the manifest map before it is written.
func candidate(t *testing.T, bin []byte, mut func(m map[string]any)) (string, string) {
	t.Helper()
	dir := t.TempDir()
	sum := digest(bin)
	if err := os.WriteFile(filepath.Join(dir, "crew"), bin, 0o755); err != nil { //nolint:gosec // G306: executable test fixture
		t.Fatal(err)
	}
	m := map[string]any{
		"schema":     1,
		"source":     map[string]any{"head": strings.Repeat("a", 40), "dirty_inputs": []string{}, "inputs_digest": "d1"},
		"binary":     map[string]any{"path": "crew", "sha256": sum, "size": len(bin)},
		"validation": map[string]any{"reproducible_rebuild": "ok"},
	}
	if mut != nil {
		mut(m)
	}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, sum
}

func installed(t *testing.T, inst *config.Instance) string {
	t.Helper()
	b, err := os.ReadFile(BinPath(inst.Root, "normalize-csv"))
	if err != nil {
		return ""
	}
	return digest(b)
}

func runPinned(t *testing.T, inst *config.Instance) (string, string, error) {
	t.Helper()
	_, out, errs, err := run(t, inst, "normalize-csv", RunOptions{})
	return strings.TrimSpace(out), errs, err
}

func TestUnpinnedDefaultStillAutoBuilds(t *testing.T) {
	t.Parallel()
	inst := fixture(t)
	s, _ := Find(inst, "normalize-csv")
	if s.Pinned() {
		t.Fatal("default must not be pinned")
	}
	for _, mode := range []string{"", "auto"} {
		x := *s
		x.BuildMode = mode
		if x.Pinned() {
			t.Fatalf("mode %q must not be pinned", mode)
		}
	}
	if r, err := Build(context.Background(), inst, s, false); err != nil || !r.Built {
		t.Fatalf("auto build: %+v %v", r, err)
	}
}

func TestPinnedMissingNeverCompiles(t *testing.T) {
	t.Parallel()
	inst, s := pinnedFixture(t)
	if _, _, err := runPinned(t, inst); fail.CodeOf(err) != fail.Runtime {
		t.Fatalf("run with no binary must error: %v", err)
	}
	for _, force := range []bool{false, true} {
		if _, err := Build(context.Background(), inst, s, force); fail.CodeOf(err) != fail.Usage {
			t.Fatalf("Build(force=%v) must refuse a pinned script: %v", force, err)
		}
	}
	if installed(t, inst) != "" {
		t.Fatal("a binary appeared without an install")
	}
}

func TestPinnedStaleRunsInstalledAndWarns(t *testing.T) {
	t.Parallel()
	inst, s := pinnedFixture(t)
	dir, sum := candidate(t, fakeBin("A"), nil)
	if _, err := Install(inst, s, dir, sum); err != nil {
		t.Fatal(err)
	}
	if out, errs, err := runPinned(t, inst); err != nil || out != "A" || errs != "" {
		t.Fatalf("clean run: %q %q %v", out, errs, err)
	}
	// Any file change under the script dir warns (conservative: tests count too)...
	testutil.WriteFile(t, inst.Root, "scripts/tooling/normalize-csv/extra_test.go", "package main\n")
	out, errs, err := runPinned(t, inst)
	if err != nil || out != "A" || !strings.Contains(errs, "source changed since install") {
		t.Fatalf("stale run: %q %q %v", out, errs, err)
	}
	if installed(t, inst) != sum {
		t.Fatal("stale source replaced the binary")
	}
	// ...a binary swapped behind strata's back warns too, and still never rebuilds.
	if err := os.WriteFile(BinPath(inst.Root, s.ID), fakeBin("EVIL!"), 0o755); err != nil { //nolint:gosec // G306: executable test fixture
		t.Fatal(err)
	}
	if _, errs, _ = runPinned(t, inst); !strings.Contains(errs, "differs from its install record") {
		t.Fatalf("tampered installed binary not flagged: %q", errs)
	}
}

func TestInstallRefusesBadCandidates(t *testing.T) {
	t.Parallel()
	inst, s := pinnedFixture(t)
	good, goodSum := candidate(t, fakeBin("A"), nil)
	if _, err := Install(inst, s, good, goodSum); err != nil {
		t.Fatal(err)
	}
	before := installed(t, inst)
	other := fakeBin("B")
	otherSum := digest(other)
	cases := map[string]func() (string, string){
		"no sha":           func() (string, string) { return good, "" },
		"short sha":        func() (string, string) { return good, goodSum[:10] },
		"upper-case sha":   func() (string, string) { return good, strings.ToUpper(goodSum) },
		"sha not manifest": func() (string, string) { return good, otherSum },
		"no manifest":      func() (string, string) { return t.TempDir(), goodSum },
		"tampered binary": func() (string, string) {
			d, sum := candidate(t, other, nil)
			_ = os.WriteFile(filepath.Join(d, "crew"), fakeBin("C"), 0o755) //nolint:gosec // G306: executable test fixture
			return d, sum
		},
		"dirty tree": func() (string, string) {
			return candidate(t, other, func(m map[string]any) { sub(m, "source")["dirty_inputs"] = []string{" M x.go"} })
		},
		"no head": func() (string, string) {
			return candidate(t, other, func(m map[string]any) { sub(m, "source")["head"] = "" })
		},
		"no inputs digest": func() (string, string) {
			return candidate(t, other, func(m map[string]any) { sub(m, "source")["inputs_digest"] = "" })
		},
		"not reproducible": func() (string, string) {
			return candidate(t, other, func(m map[string]any) { m["validation"] = map[string]any{} })
		},
		"bad schema": func() (string, string) { return candidate(t, other, func(m map[string]any) { m["schema"] = 9 }) },
		"path escapes": func() (string, string) {
			return candidate(t, other, func(m map[string]any) { sub(m, "binary")["path"] = "../crew" })
		},
		"empty binary": func() (string, string) { return candidate(t, nil, nil) },
		"symlink binary": func() (string, string) {
			d, sum := candidate(t, other, nil)
			target := filepath.Join(t.TempDir(), "real")
			_ = os.WriteFile(target, other, 0o755) //nolint:gosec // G306: executable test fixture
			_ = os.Remove(filepath.Join(d, "crew"))
			_ = os.Symlink(target, filepath.Join(d, "crew"))
			return d, sum
		},
		"wrong size": func() (string, string) {
			return candidate(t, other, func(m map[string]any) { sub(m, "binary")["size"] = 3 })
		},
	}
	for name, mk := range cases {
		d, sum := mk()
		if _, err := Install(inst, s, d, sum); err == nil {
			t.Errorf("%s: install must be refused", name)
		}
		if got := installed(t, inst); got != before {
			t.Fatalf("%s: refusal changed the installed binary (%s != %s)", name, short(got), short(before))
		}
	}
	// An unpinned script cannot be installed over either.
	u := *s
	u.BuildMode = ""
	if _, err := Install(inst, &u, good, goodSum); fail.CodeOf(err) != fail.Usage {
		t.Fatalf("unpinned install: %v", err)
	}
}

func TestInstallExactHashRetainsPriorAndRollsBack(t *testing.T) {
	t.Parallel()
	inst, s := pinnedFixture(t)
	dA, sA := candidate(t, fakeBin("A"), nil)
	dB, sB := candidate(t, fakeBin("B"), nil)
	r, err := Install(inst, s, dA, sA)
	if err != nil || r.Previous != "" || installed(t, inst) != sA {
		t.Fatalf("first install: %+v %v", r, err)
	}
	if fi, _ := os.Stat(BinPath(inst.Root, s.ID)); fi.Mode().Perm()&0o111 == 0 {
		t.Fatal("installed binary is not executable")
	}
	if r, err = Install(inst, s, dB, sB); err != nil || r.Previous != sA || installed(t, inst) != sB {
		t.Fatalf("second install: %+v %v", r, err)
	}
	kept, err := os.ReadFile(filepath.Join(retainedPath(inst.Root, s.ID), sA))
	if err != nil || digest(kept) != sA {
		t.Fatalf("prior binary not retained exactly: %v", err)
	}
	rec, err := readRecord(inst.Root, s.ID)
	if err != nil || rec.SHA256 != sB || rec.PreviousSHA256 != sA || rec.SourceHead == "" || rec.Action != "install" {
		t.Fatalf("record: %+v %v", rec, err)
	}
	if out, errs, err := runPinned(t, inst); err != nil || out != "B" || errs != "" {
		t.Fatalf("run after install: %q %q %v", out, errs, err)
	}
	// Rollback restores exactly A, is reversible, and a re-install of the same bytes keeps the real previous.
	if r, err = Rollback(inst, s, ""); err != nil || installed(t, inst) != sA || r.Previous != sB {
		t.Fatalf("rollback: %+v %v", r, err)
	}
	if out, _, _ := runPinned(t, inst); out != "A" {
		t.Fatalf("rolled back binary runs %q", out)
	}
	if _, err = Rollback(inst, s, ""); err != nil || installed(t, inst) != sB {
		t.Fatalf("roll forward: %v", err)
	}
	if r, err = Install(inst, s, dB, sB); err != nil || !r.Unchanged || r.Previous != sA {
		t.Fatalf("idempotent reinstall: %+v %v", r, err)
	}
	// Refusals: unknown hash, traversal, corrupt retained copy.
	for _, bad := range []string{strings.Repeat("0", 64), "../../etc/passwd", "x"} {
		if _, err := Rollback(inst, s, bad); err == nil {
			t.Fatalf("rollback %q must be refused", bad)
		}
	}
	if err := os.WriteFile(filepath.Join(retainedPath(inst.Root, s.ID), sA), fakeBin("rot"), 0o755); err != nil { //nolint:gosec // G306: executable test fixture
		t.Fatal(err)
	}
	if _, err := Rollback(inst, s, sA); fail.CodeOf(err) != fail.Runtime || installed(t, inst) != sB {
		t.Fatalf("corrupt retained copy must not be installed: %v", err)
	}
}

func TestRetainedHistoryIsBounded(t *testing.T) {
	t.Parallel()
	inst, s := pinnedFixture(t)
	for i := range retainKeep + 3 {
		d, sum := candidate(t, fakeBin(fmt.Sprint("v", i)), nil)
		if _, err := Install(inst, s, d, sum); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Millisecond) // distinct mtimes
	}
	ents, _ := os.ReadDir(retainedPath(inst.Root, s.ID))
	n := 0
	for _, e := range ents {
		if sha256Hex.MatchString(e.Name()) {
			n++
		}
	}
	if n > retainKeep {
		t.Fatalf("retained %d > %d", n, retainKeep)
	}
	if _, err := Rollback(inst, s, ""); err != nil {
		t.Fatalf("the immediate previous must survive pruning: %v", err)
	}
}

func TestInstallConcurrencyGuard(t *testing.T) {
	t.Parallel()
	inst, s := pinnedFixture(t)
	dA, sA := candidate(t, fakeBin("A"), nil)
	dB, sB := candidate(t, fakeBin("B"), nil)
	if _, err := Install(inst, s, dA, sA); err != nil {
		t.Fatal(err)
	}
	// Racing installs serialise: both succeed, the result is one whole candidate, readers never see a torn file.
	stop := make(chan struct{})
	var rd sync.WaitGroup
	bad := make(chan string, 1)
	rd.Add(1)
	go func() {
		defer rd.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if b, err := os.ReadFile(BinPath(inst.Root, s.ID)); err == nil {
				if h := digest(b); h != sA && h != sB {
					select {
					case bad <- h:
					default:
					}
				}
			}
		}
	}()
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, sum := dA, sA
			if i%2 == 1 {
				d, sum = dB, sB
			}
			_, err := Install(inst, s, d, sum)
			errs <- err
		}()
	}
	wg.Wait()
	close(stop)
	rd.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("racing install: %v", err)
		}
	}
	select {
	case h := <-bad:
		t.Fatalf("reader saw a torn binary %s", short(h))
	default:
	}
	if got := installed(t, inst); got != sA && got != sB {
		t.Fatalf("final binary %s is neither candidate", short(got))
	}
	rec, err := readRecord(inst.Root, s.ID)
	if err != nil || rec.SHA256 != installed(t, inst) {
		t.Fatalf("record disagrees with binary: %+v %v", rec, err)
	}
	// A held lock fails fast with the Locked code instead of hanging or overwriting.
	// (the wait is global; other parallel tests only ever wait for locks held for milliseconds)
	installLockWait.Store(int64(50 * time.Millisecond))
	defer installLockWait.Store(int64(30 * time.Second))
	held, err := fsutil.TryLock(BinPath(inst.Root, s.ID) + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Unlock() }()
	before := installed(t, inst)
	if _, err := Install(inst, s, dB, sB); fail.CodeOf(err) != fail.Locked {
		t.Fatalf("held lock: %v", err)
	}
	if _, err := Rollback(inst, s, ""); fail.CodeOf(err) != fail.Locked || installed(t, inst) != before {
		t.Fatalf("rollback under lock: %v", err)
	}
}

func TestPinnedFailsClosedOnUnknownBuildValue(t *testing.T) {
	t.Parallel()
	s := &Script{ID: "x", Runtime: RuntimeGo, BuildMode: "pinnned"}
	if !s.Pinned() {
		t.Fatal("a typo in build: must fail closed (pinned), not silently auto-build")
	}
}

func sub(m map[string]any, k string) map[string]any {
	v, _ := m[k].(map[string]any)
	return v
}
