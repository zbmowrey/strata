package scripts

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zeebo/xxh3"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
)

// BinDir is the compiled-script cache, relative to the instance root.
const BinDir = ".strata/bin"

// CargoTargetDir is the shared cargo target directory, relative to the
// instance root: Rust scripts are separate crates, so sharing it compiles
// common dependencies once.
const CargoTargetDir = ".strata/cargo-target"

// Compiled reports whether scripts of runtime rt are built into BinDir.
func Compiled(rt string) bool { return rt == RuntimeGo || rt == RuntimeRust }

// BinPath returns the cached binary path of a compiled script.
func BinPath(root, id string) string { return filepath.Join(root, filepath.FromSlash(BinDir), id) }

// scriptsDir is the absolute scripts root of the instance.
func scriptsDir(inst *config.Instance) string {
	return filepath.Join(inst.Root, filepath.FromSlash(inst.Config.Paths.Scripts))
}

// SourceHash hashes everything a compiled script's binary depends on (docs/spec/04 §7).
// Go: the script directory, scripts/lib/go, and scripts/go.mod + go.sum.
// Rust: the script crate (its Cargo.toml and Cargo.lock included) and
// scripts/lib/rust; build output under target/ is skipped.
func SourceHash(inst *config.Instance, s *Script) (string, error) {
	sd := scriptsDir(inst)
	h := xxh3.New()
	add := func(p string) error {
		b, err := os.ReadFile(p) //nolint:gosec // G304: files under the instance's scripts tree
		if err != nil {
			return err //nolint:wrapcheck // wrapped once by the caller below
		}
		rel, _ := filepath.Rel(sd, p)
		_, _ = h.WriteString(filepath.ToSlash(rel) + "\x00")
		_, _ = h.Write(b)
		_, _ = h.WriteString("\x00")
		return nil
	}
	lib, modFiles := filepath.Join(sd, "lib", "go"), []string{"go.mod", "go.sum"}
	if s.Runtime == RuntimeRust {
		lib, modFiles = filepath.Join(sd, "lib", "rust"), nil
	}
	for _, root := range []string{s.AbsDir(inst.Root), lib} {
		files, err := treeFiles(root)
		if err != nil {
			return "", fmt.Errorf("hash %s: %w", s.ID, err)
		}
		for _, f := range files {
			if err := add(f); err != nil {
				return "", fmt.Errorf("hash %s: %w", s.ID, err)
			}
		}
	}
	for _, f := range modFiles {
		if err := add(filepath.Join(sd, f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("hash %s: %w", s.ID, err)
		}
	}
	sum := h.Sum128().Bytes()
	return hex.EncodeToString(sum[:]), nil
}

// treeFiles lists regular files under root, sorted (missing root = none).
func treeFiles(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return filepath.SkipDir
			}
			return err
		}
		if d.IsDir() && d.Name() != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "target") {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // wrapped by the caller
	}
	slices.Sort(out)
	return out, nil
}

// BuildResult describes one build.
type BuildResult struct {
	ID     string
	Binary string
	Built  bool // false = cache hit
}

// Build compiles a Go or Rust script into the cache unless its recorded
// source hash is current. force rebuilds regardless.
func Build(ctx context.Context, inst *config.Instance, s *Script, force bool) (BuildResult, error) {
	res := BuildResult{ID: s.ID, Binary: BinPath(inst.Root, s.ID)}
	if !Compiled(s.Runtime) {
		return res, fail.New(fail.Usage, "only Go and Rust scripts are compiled; other runtimes run directly", "script %s has runtime %q", s.ID, s.Runtime)
	}
	if s.Pinned() { // every route (run, build <id>, --force, --all) ends here
		return res, errPinned(s)
	}
	hash, err := SourceHash(inst, s)
	if err != nil {
		return res, err
	}
	stamp := res.Binary + ".hash"
	if !force && cacheCurrent(res.Binary, stamp, hash) {
		return res, nil
	}
	lock, err := fsutil.LockWait(res.Binary+".lock", 2*time.Minute)
	if err != nil {
		return res, fmt.Errorf("build %s: %w", s.ID, err)
	}
	defer func() { _ = lock.Unlock() }()
	if !force && cacheCurrent(res.Binary, stamp, hash) { // built by another process meanwhile
		return res, nil
	}
	compile := goBuild
	if s.Runtime == RuntimeRust {
		compile = cargoBuild
	}
	if err := compile(ctx, inst, s, res.Binary); err != nil {
		return res, err
	}
	// Re-hash: the first cargo build writes the crate's Cargo.lock.
	if hash, err = SourceHash(inst, s); err != nil {
		return res, err
	}
	if err := fsutil.WriteAtomic(stamp, []byte(hash+"\n"), 0o600); err != nil {
		return res, err
	}
	res.Built = true
	return res, nil
}

func cacheCurrent(bin, stamp, hash string) bool {
	if _, err := os.Stat(bin); err != nil {
		return false
	}
	b, err := os.ReadFile(stamp) //nolint:gosec // G304: engine-owned cache file
	return err == nil && strings.TrimSpace(string(b)) == hash
}

// goBuild runs `go build` for the script package inside the scripts module.
func goBuild(ctx context.Context, inst *config.Instance, s *Script, out string) error {
	if _, err := exec.LookPath("go"); err != nil {
		return fail.New(fail.Runtime, "install Go (https://go.dev/dl/)", "go toolchain not found on PATH")
	}
	sd := scriptsDir(inst)
	rel, err := filepath.Rel(sd, s.AbsDir(inst.Root))
	if err != nil || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("script %s is outside %s", s.ID, sd)
	}
	tmp := out + ".tmp"
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", tmp, "./"+filepath.ToSlash(rel)) //nolint:gosec // G204: fixed argv; rel is the script's own directory
	cmd.Dir = sd
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := os.MkdirAll(filepath.Dir(out), 0o750); err != nil {
		return fmt.Errorf("build %s: %w", s.ID, err)
	}
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmp)
		return fail.New(fail.Runtime, "fix the compile errors above, then retry", "build %s failed: %v\n%s", s.ID, err, strings.TrimSpace(stderr.String()))
	}
	if err := os.Rename(tmp, out); err != nil {
		return fmt.Errorf("build %s: %w", s.ID, err)
	}
	return nil
}

// cargoBuild runs `cargo build --release` for the script crate into the
// shared target directory, then moves the binary into the cache.
func cargoBuild(ctx context.Context, inst *config.Instance, s *Script, out string) error {
	if _, err := exec.LookPath("cargo"); err != nil {
		return fail.New(fail.Runtime, "install Rust via rustup (https://rustup.rs) and put cargo on PATH", "cargo not found on PATH")
	}
	manifest := filepath.Join(s.AbsDir(inst.Root), "Cargo.toml")
	if _, err := os.Stat(manifest); err != nil {
		return fail.New(fail.Runtime, "a Rust script is a crate: add Cargo.toml (strata new script --runtime rust scaffolds one)", "script %s has no Cargo.toml", s.ID)
	}
	target := filepath.Join(inst.Root, filepath.FromSlash(CargoTargetDir))
	cmd := exec.CommandContext(ctx, "cargo", "build", "--release", "--quiet", "--manifest-path", manifest, "--bin", s.ID) //nolint:gosec // G204: fixed argv; manifest is the script's own Cargo.toml
	cmd.Dir = s.AbsDir(inst.Root)
	cmd.Env = append(withoutShimSDK(os.Environ()), "CARGO_TARGET_DIR="+target)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := os.MkdirAll(filepath.Dir(out), 0o750); err != nil {
		return fmt.Errorf("build %s: %w", s.ID, err)
	}
	if err := cmd.Run(); err != nil {
		return fail.New(fail.Runtime, "fix the compile errors above, then retry", "build %s failed: %v\n%s", s.ID, err, strings.TrimSpace(stderr.String()))
	}
	return copyBinary(filepath.Join(target, "release", s.ID), out)
}

// shimSDK is the SDK that Apple's /usr/bin tools choose by default.
const shimSDK = "/Library/Developer/CommandLineTools/SDKs/MacOSX.sdk"

// withoutShimSDK returns env without an SDKROOT that one of Apple's /usr/bin
// tools chose. With SDKROOT unset, /usr/bin/git hands its hooks the SDK of the
// Command Line Tools even when Xcode is selected, and Xcode's linker cannot
// read a newer SDK. Without the variable rustc asks xcrun for the SDK of the
// selected toolchain. The tools add their /usr/local entries to CPATH and
// LIBRARY_PATH only when they chose the SDK, so one the user set stays, even
// if it is the same path.
func withoutShimSDK(env []string) []string {
	if !slices.Contains(env, "SDKROOT="+shimSDK) ||
		!endsPathList(env, "CPATH", "/usr/local/include") || !endsPathList(env, "LIBRARY_PATH", "/usr/local/lib") {
		return env
	}
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return strings.HasPrefix(kv, "SDKROOT=") })
}

// endsPathList reports whether the colon-separated variable name ends in dir.
func endsPathList(env []string, name, dir string) bool {
	return slices.ContainsFunc(env, func(kv string) bool {
		k, v, _ := strings.Cut(kv, "=")
		return k == name && (v == dir || strings.HasSuffix(v, ":"+dir))
	})
}

// copyBinary copies the built binary into the cache atomically (cargo
// reuses its output path, so the cache never aliases it).
func copyBinary(src, dst string) error {
	b, err := os.ReadFile(src) //nolint:gosec // G304: cargo output under the engine-owned target dir
	if err != nil {
		return fmt.Errorf("read built binary: %w", err)
	}
	if err := fsutil.WriteAtomic(dst, b, 0o755); err != nil {
		return fmt.Errorf("cache binary: %w", err)
	}
	return nil
}
