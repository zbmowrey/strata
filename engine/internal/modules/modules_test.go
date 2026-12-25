package modules

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/gitenv"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func commit(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "x"}} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "commit.gpgsign=false", "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
		cmd.Env = gitenv.Clean(os.Environ())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// pair returns a consumer of module "pool" and the provider's directory.
func pair(t *testing.T, export string) (inst *config.Instance, provider string) {
	t.Helper()
	provider = t.TempDir()
	testutil.WriteFile(t, provider, ".strata/config.toml", export)
	testutil.WriteFile(t, provider, "knowledge/ops/a.md", "alpha\n")
	testutil.WriteFile(t, provider, "knowledge/ops/empty.md", "")
	testutil.WriteFile(t, provider, "knowledge/ops/ünïcode name.md", "no newline at the end")
	testutil.WriteFile(t, provider, "knowledge/ops/data.json", "{}")
	commit(t, provider)
	home := t.TempDir()
	testutil.WriteFile(t, home, ".strata/config.toml", "[[modules]]\nname = \"pool\"\npath = \""+provider+"\"\n")
	inst, err := config.Open(home, "")
	if err != nil {
		t.Fatal(err)
	}
	return inst, provider
}

const opsExport = "[export]\npaths = [\"knowledge/ops/**\"]\n"

func TestSyncCopiesBytesAndRepairs(t *testing.T) {
	t.Parallel()
	inst, _ := pair(t, opsExport)
	res, err := Sync(t.Context(), inst, inst.Config.Modules[0], false)
	if err != nil || res.Files != 3 || res.Changed != 3 || !res.Moved {
		t.Fatalf("sync: %+v %v", res, err)
	}
	m, err := Open(inst, "pool")
	if err != nil || !strings.HasPrefix(m.Label(), "pool @ "+Short(res.Pin.Commit)+" (") || m.Inst.Config.Telemetry.Enabled || len(m.Inst.Config.Modules) != 0 {
		t.Fatalf("open: %+v %v", m, err)
	}
	ops := filepath.Join(Dir(inst, "pool"), "knowledge", "ops")
	for name, want := range map[string]string{"a.md": "alpha\n", "empty.md": "", "ünïcode name.md": "no newline at the end"} {
		if got, err := os.ReadFile(filepath.Join(ops, name)); err != nil || string(got) != want {
			t.Errorf("%s = %q %v", name, got, err)
		}
	}
	// A sync undoes edits to the copy: one changed file, one stray file.
	testutil.WriteFile(t, ops, "a.md", "edited")
	testutil.WriteFile(t, ops, "stray.md", "stray")
	if res, err := Sync(t.Context(), inst, inst.Config.Modules[0], false); err != nil || res.Changed != 2 || res.Moved {
		t.Errorf("repair: %+v %v", res, err)
	}
}

func TestExportedPaths(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Export.Paths = []string{"knowledge/**"}
	for name, want := range map[string]bool{
		"knowledge/ops/a.md": true, "knowledge/a.md": true, "knowledge/ops/a.txt": false, "scripts/a.md": false, "knowledge.md": false,
		"knowledge/_private/a.md": false, "knowledge/ops/_x/a.md": false, "knowledge/_a.md": false, "knowledge/../secrets/a.md": false,
	} {
		if got := exported(cfg, name); got != want {
			t.Errorf("exported(%q) = %v", name, got)
		}
	}
}

func TestSelectAndSplitID(t *testing.T) {
	t.Parallel()
	inst := &config.Instance{Config: config.Config{Modules: []config.Module{{Name: "a"}, {Name: "b"}}}}
	if got, err := Select(inst, []string{"local", "b", "all", "b"}); err != nil || !slices.Equal(got, []string{"local", "b", "a"}) {
		t.Errorf("Select = %v %v", got, err)
	}
	for _, names := range [][]string{{"c"}, {}} {
		if _, err := Select(inst, names); fail.CodeOf(err) != fail.Usage {
			t.Errorf("Select(%v): %v", names, err)
		}
	}
	if _, err := Select(&config.Instance{}, []string{"all"}); fail.CodeOf(err) != fail.Usage {
		t.Errorf("no modules: %v", err)
	}
	for id, want := range map[string]string{"a:x#s": "x#s", "c:x": "", "a:": "", "plain": ""} {
		if _, rest, ok := SplitID(inst, id); rest != want && ok {
			t.Errorf("SplitID(%q) = %q %v", id, rest, ok)
		}
	}
}

func TestStatusAndFailures(t *testing.T) {
	t.Parallel()
	inst, provider := pair(t, opsExport)
	problem := func() string {
		t.Helper()
		st, err := Status(t.Context(), inst)
		if err != nil || len(st) != 1 {
			t.Fatalf("status: %+v %v", st, err)
		}
		return st[0].Problem
	}
	if p := problem(); p != "not synced" {
		t.Errorf("before the sync: %q", p)
	}
	if _, err := Sync(t.Context(), inst, inst.Config.Modules[0], false); err != nil {
		t.Fatal(err)
	}
	if p := problem(); p != "" {
		t.Errorf("after the sync: %q", p)
	}
	if files, err := Exports(t.Context(), &config.Instance{Root: provider}, "HEAD"); err != nil || len(files) != 3 {
		t.Errorf("exports: %v %v", files, err)
	}
	if _, err := Exports(t.Context(), &config.Instance{Root: provider}, "--all"); fail.CodeOf(err) != fail.Usage {
		t.Errorf("a ref that looks like a flag: %v", err)
	}
	// A pin the provider does not have, then a provider that is gone.
	if err := writeLock(inst, map[string]Pin{"pool": {Path: provider, Commit: strings.Repeat("0", 40)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(t.Context(), inst, inst.Config.Modules[0], false); err == nil || !strings.Contains(err.Error(), "pinned commit 0000000 is not in") {
		t.Errorf("unknown pin: %v", err)
	}
	if _, err := Sync(t.Context(), inst, inst.Config.Modules[0], true); err != nil {
		t.Errorf("update repairs the pin: %v", err)
	}
	if err := os.RemoveAll(provider); err != nil {
		t.Fatal(err)
	}
	if p := problem(); !strings.Contains(p, "not readable") {
		t.Errorf("provider gone: %q", p)
	}
	if _, err := Open(inst, "pool"); err != nil {
		t.Errorf("the copy works without the provider: %v", err)
	}
	testutil.WriteFile(t, inst.Root, ".strata/"+LockFile, "not toml [")
	if _, err := Open(inst, "pool"); err == nil {
		t.Error("a broken lock file was accepted")
	}
}

// syncPool runs Sync on the only module of the instance at root, read afresh.
func syncPool(t *testing.T, root string, update bool) (*config.Instance, *Synced, error) {
	t.Helper()
	inst, err := config.Open(root, "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := Sync(t.Context(), inst, inst.Config.Modules[0], update)
	return inst, res, err
}

// copied returns every byte under the module's copy, index included.
func copied(t *testing.T, inst *config.Instance) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(Dir(inst, "pool"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		b.WriteString(p + "\n" + string(raw) + "\n")
		return err
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return b.String()
}

// A pin set by hand to a commit from before the grant must not reach the text
// that was cleaned up before granting it.
func TestPinCannotReachBehindTheGrant(t *testing.T) {
	t.Parallel()
	inst, dir := pair(t, "")
	testutil.WriteFile(t, dir, "knowledge/ops/a.md", "names a person\n")
	commit(t, dir)
	old, err := (provider{root: dir}).commit(t.Context(), mainBranch)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, dir, "knowledge/ops/a.md", "clean\n")
	testutil.WriteFile(t, dir, ".strata/config.toml", opsExport)
	commit(t, dir)
	if err := writeLock(inst, map[string]Pin{"pool": {Path: dir, Commit: old}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := syncPool(t, inst.Root, false); err == nil || !strings.Contains(err.Error(), "exports nothing") {
		t.Errorf("a pin from before the grant: %v", err)
	}
	if strings.Contains(copied(t, inst), "names a person") {
		t.Error("text from before the grant was copied")
	}
}

// Rewritten history: the purged text must leave with the next sync.
func TestRewrittenHistoryDropsTheCopy(t *testing.T) {
	t.Parallel()
	inst, provider := pair(t, opsExport)
	if _, _, err := syncPool(t, inst.Root, false); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(provider, ".git")); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, provider, "knowledge/ops/a.md", "purged\n")
	commit(t, provider)
	st, err := Status(t.Context(), inst)
	if err != nil || !strings.Contains(st[0].Problem, "no longer in the provider's main") {
		t.Errorf("status: %+v %v", st, err)
	}
	if _, _, err := syncPool(t, inst.Root, false); err == nil || copied(t, inst) != "" {
		t.Errorf("the old copy survived: %v", err)
	}
	if _, _, err := syncPool(t, inst.Root, true); err != nil {
		t.Errorf("update: %v", err)
	}
}

func TestRepointedAndUndeclared(t *testing.T) {
	t.Parallel()
	inst, _ := pair(t, opsExport)
	if _, _, err := syncPool(t, inst.Root, false); err != nil {
		t.Fatal(err)
	}
	_, other := pair(t, opsExport)
	testutil.WriteFile(t, other, "knowledge/ops/a.md", "from the other one\n")
	commit(t, other)
	declare := func(name, path string) *config.Instance {
		t.Helper()
		testutil.WriteFile(t, inst.Root, ".strata/config.toml", "[[modules]]\nname = \""+name+"\"\npath = \""+path+"\"\n")
		in, err := config.Open(inst.Root, "")
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	in := declare("pool", other)
	if _, err := Open(in, "pool"); fail.CodeOf(err) != fail.Usage {
		t.Errorf("a re-pointed module still serves the old repository: %v", err)
	}
	if st, err := Status(t.Context(), in); err != nil || st[0].Problem != "not synced" || st[0].Pin.Commit != "" {
		t.Errorf("status: %+v %v", st, err)
	}
	if _, res, err := syncPool(t, inst.Root, false); err != nil || !res.Moved || !strings.Contains(copied(t, inst), "from the other one") {
		t.Errorf("re-pointed: %+v %v", res, err)
	}
	// A re-pointed module whose new repository refuses keeps nothing.
	in = declare("pool", t.TempDir())
	if _, _, err := syncPool(t, inst.Root, false); err == nil || copied(t, in) != "" {
		t.Errorf("the old copy survived: %v", err)
	}
	in = declare("rink", other)
	if gone, err := Tidy(in); err != nil || !slices.Equal(gone, []string{"pool"}) {
		t.Errorf("tidy: %v %v", gone, err)
	}
	if pins, err := ReadLock(in); err != nil || len(pins) != 0 {
		t.Errorf("pins: %v %v", pins, err)
	}
}

// Narrowed exports and a moved knowledge directory start the copy afresh, and
// a rename that changes only case keeps the note.
func TestProviderChangesLeaveNoTrace(t *testing.T) {
	t.Parallel()
	inst, provider := pair(t, opsExport)
	if _, _, err := syncPool(t, inst.Root, false); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, Dir(inst, "pool"), ".strata/index.db", "title of a withdrawn note")
	testutil.WriteFile(t, provider, ".strata/config.toml", "[export]\npaths = [\"knowledge/ops/a.md\", \"knowledge/ops/A.md\"]\n")
	commit(t, provider)
	if _, res, err := syncPool(t, inst.Root, true); err != nil || res.Files != 1 || strings.Contains(copied(t, inst), "withdrawn") {
		t.Errorf("narrowed: %+v %v", res, err)
	}
	for _, step := range []string{"tmp.md", "A.md"} {
		from := map[string]string{"tmp.md": "a.md", "A.md": "tmp.md"}[step]
		if err := os.Rename(filepath.Join(provider, "knowledge", "ops", from), filepath.Join(provider, "knowledge", "ops", step)); err != nil {
			t.Fatal(err)
		}
		commit(t, provider)
	}
	if _, res, err := syncPool(t, inst.Root, true); err != nil || res.Files != 1 || !strings.Contains(copied(t, inst), "alpha") {
		t.Errorf("case-only rename: %+v %v", res, err)
	}
	if err := os.Rename(filepath.Join(provider, "knowledge"), filepath.Join(provider, "notes")); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, provider, ".strata/config.toml", "[paths]\nknowledge = \"notes\"\n[export]\npaths = [\"notes/ops/empty.md\"]\n")
	commit(t, provider)
	if _, res, err := syncPool(t, inst.Root, true); err != nil || res.Files != 1 || strings.Contains(copied(t, inst), "alpha") {
		t.Errorf("moved knowledge directory: %+v %v", res, err)
	}
}
