package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func pinCand(t *testing.T, bin []byte, mutate func(m map[string]any)) (string, string) {
	t.Helper()
	dir, h := t.TempDir(), sha256.Sum256(bin)
	sum := hex.EncodeToString(h[:])
	if err := os.WriteFile(filepath.Join(dir, "crew"), bin, 0o755); err != nil { //nolint:gosec // G306: executable test fixture
		t.Fatal(err)
	}
	m := map[string]any{
		"schema":     1,
		"source":     map[string]any{"head": strings.Repeat("b", 40), "dirty_inputs": []string{}, "inputs_digest": "d"},
		"binary":     map[string]any{"path": "crew", "sha256": sum, "size": len(bin)},
		"validation": map[string]any{"reproducible_rebuild": "ok"},
	}
	if mutate != nil {
		mutate(m)
	}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, sum
}

func fileSum(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// The whole pinned lifecycle through the real CLI: auto default untouched,
// pinned missing/stale, bulk and force protection, tampered candidates,
// install, rollback.
func TestScriptsPinnedLifecycle(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	bin := filepath.Join(dir, ".strata", "bin", "normalize-csv")
	// Pin only normalize-csv; check-migrations stays on the auto default.
	y := filepath.Join(dir, "scripts", "tooling", "normalize-csv", "script.yaml")
	b, _ := os.ReadFile(y)
	if err := os.WriteFile(y, append(b, "build: pinned\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	// Auto default: still builds on demand, bulk build skips only the pinned one.
	if out, _, code := run(t, "--root", dir, "scripts", "build", "check-migrations"); code != 0 || out != "check-migrations\tbuilt\n" {
		t.Fatalf("auto build: %d %q", code, out)
	}
	out, _, code := run(t, "--root", dir, "scripts", "build", "--all", "--force")
	if code != 0 || !strings.Contains(out, "normalize-csv\tpinned (skipped") || strings.Count(out, "built") != 3 {
		t.Fatalf("bulk force: %d %q", code, out)
	}
	if fileSum(t, bin) != "" {
		t.Fatal("bulk build created the pinned binary")
	}
	// Pinned missing: run, build <id>, build <id> --force all refuse and compile nothing.
	if _, errs, code := run(t, "--root", dir, "run", "normalize-csv", "--", "--help"); code != fail.Runtime || !strings.Contains(errs, "no installed binary") {
		t.Fatalf("run missing: %d %q", code, errs)
	}
	for _, args := range [][]string{{"build", "normalize-csv"}, {"build", "normalize-csv", "--force"}} {
		if _, errs, code := run(t, append([]string{"--root", dir, "scripts"}, args...)...); code != fail.Usage || !strings.Contains(errs, "is pinned") {
			t.Fatalf("%v: %d %q", args, code, errs)
		}
	}
	if fileSum(t, bin) != "" {
		t.Fatal("a refused build left a binary")
	}
	// Tampered / wrong-hash candidates are refused; nothing is installed.
	good := []byte("#!/bin/sh\necho one\n")
	cd, sum := pinCand(t, good, nil)
	for name, args := range map[string][]string{
		"no sha":    {"--candidate", cd},
		"wrong sha": {"--candidate", cd, "--sha256", strings.Repeat("1", 64)},
		"no cand":   {"--sha256", sum},
	} {
		if _, _, code := run(t, append([]string{"--root", dir, "scripts", "install", "normalize-csv"}, args...)...); code != fail.Usage {
			t.Fatalf("%s: code %d", name, code)
		}
	}
	if err := os.WriteFile(filepath.Join(cd, "crew"), []byte("#!/bin/sh\necho evil\n"), 0o755); err != nil { //nolint:gosec // G306: executable test fixture
		t.Fatal(err)
	}
	if _, errs, code := run(t, "--root", dir, "scripts", "install", "normalize-csv", "--candidate", cd, "--sha256", sum); code != fail.Usage || !strings.Contains(errs, "tampered") || fileSum(t, bin) != "" {
		t.Fatalf("tampered: %d %q", code, errs)
	}
	if _, _, code := run(t, "--root", dir, "scripts", "install", "check-migrations", "--candidate", cd, "--sha256", sum); code != fail.Usage {
		t.Fatalf("install on unpinned: %d", code)
	}
	// Valid install lands the exact hash and runs.
	cd, sum = pinCand(t, good, nil)
	if out, _, code := run(t, "--root", dir, "scripts", "install", "normalize-csv", "--candidate", cd, "--sha256", sum); code != 0 || out != "normalize-csv\tinstalled\t"+sum+"\tprevious=none\n" || fileSum(t, bin) != sum {
		t.Fatalf("install: %d %q", code, out)
	}
	if out, errs, code := run(t, "--root", dir, "run", "normalize-csv"); code != 0 || out != "one\n" || errs != "" {
		t.Fatalf("run installed: %d %q %q", code, out, errs)
	}
	// Stale source: runs the installed binary, warns, never rebuilds, bulk and force still skip it.
	testutil.WriteFile(t, dir, "scripts/tooling/normalize-csv/main.go", "package main\n\nfunc main() { panic(\"dirty\") }\n")
	if out, errs, code := run(t, "--root", dir, "run", "normalize-csv"); code != 0 || out != "one\n" || !strings.Contains(errs, "source changed since install") {
		t.Fatalf("stale: %d %q %q", code, out, errs)
	}
	run(t, "--root", dir, "scripts", "build", "--all", "--force")
	run(t, "--root", dir, "scripts", "build", "normalize-csv", "--force")
	if fileSum(t, bin) != sum {
		t.Fatal("dirty source replaced the installed binary")
	}
	// Second install retains the first; rollback restores its exact hash.
	cd2, sum2 := pinCand(t, []byte("#!/bin/sh\necho two\n"), nil)
	if out, _, code := run(t, "--root", dir, "scripts", "install", "normalize-csv", "--candidate", cd2, "--sha256", sum2); code != 0 || !strings.HasSuffix(out, "previous="+sum+"\n") || fileSum(t, bin) != sum2 {
		t.Fatalf("install 2: %d %q", code, out)
	}
	if out, _, code := run(t, "--root", dir, "scripts", "rollback", "normalize-csv"); code != 0 || !strings.HasPrefix(out, "normalize-csv\trolled-back\t"+sum) || fileSum(t, bin) != sum {
		t.Fatalf("rollback: %d %q", code, out)
	}
	if _, _, code := run(t, "--root", dir, "scripts", "rollback", "normalize-csv", "--sha256", strings.Repeat("0", 64)); code != fail.Usage || fileSum(t, bin) != sum {
		t.Fatalf("rollback unknown: %d", code)
	}
}

func TestLintRejectsUnknownBuildMode(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	y := filepath.Join(dir, "scripts", "tooling", "normalize-csv", "script.yaml")
	b, _ := os.ReadFile(y)
	if err := os.WriteFile(y, append(b, "build: pinnned\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, code := run(t, "--root", dir, "lint", "scripts/tooling/normalize-csv"); code != fail.Blocking || !strings.Contains(out, "build") {
		t.Fatalf("typo build value must fail lint: %d %q", code, out)
	}
	if err := os.WriteFile(y, append(b, "build: pinned\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, code := run(t, "--root", dir, "lint", "scripts/tooling/normalize-csv"); code != 0 {
		t.Fatalf("build: pinned must lint clean: %d %q", code, out)
	}
}
