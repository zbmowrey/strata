package modules

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/gitenv"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/search"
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

// The copy does not carry the provider's format number, so sync checks it.
func TestSyncRefusesANewerFormat(t *testing.T) {
	t.Parallel()
	inst, provider := pair(t, opsExport)
	if _, err := Sync(t.Context(), inst, inst.Config.Modules[0], false); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, provider, ".strata/format", "2\n")
	commit(t, provider)
	if _, err := Sync(t.Context(), inst, inst.Config.Modules[0], true); fail.CodeOf(err) != fail.Format {
		t.Fatalf("update: %v", err)
	}
	if _, err := Open(inst, "pool"); err != nil { // the copy at the old pin is kept
		t.Fatalf("open: %v", err)
	}
	if _, err := Sync(t.Context(), inst, inst.Config.Modules[0], false); err != nil {
		t.Fatalf("sync at the old pin: %v", err)
	}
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
	private := cfg
	private.Paths.Knowledge = "knowledge/_private"
	if exported(private, "knowledge/_private/a.md") {
		t.Error("a knowledge directory inside _private was exported")
	}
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

// The lock file is tracked by git, so a name in it can come from anyone. One
// that is not a module name must delete nothing, inside the cache or outside.
func TestLockNamesCannotLeaveTheCache(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"../../../knowledge", "../../../../victim", "x/../../../../knowledge", "", ".", "..", "/", "pool/knowledge", "Pool"} {
		inst, provider := pair(t, opsExport)
		if _, _, err := syncPool(t, inst.Root, false); err != nil {
			t.Fatal(err)
		}
		// The instance one level down, so that its neighbour is ours to lose.
		root := filepath.Join(inst.Root, "home")
		testutil.WriteFile(t, inst.Root, "victim/keep.txt", "keep")
		testutil.WriteFile(t, root, "knowledge/own/mine.md", "mine")
		testutil.WriteFile(t, root, ".strata/config.toml", "[[modules]]\nname = \"pool\"\npath = \""+provider+"\"\n")
		in, _, err := syncPool(t, root, false)
		if err != nil {
			t.Fatal(err)
		}
		lock := "['" + name + "']\npath = 'x'\ncommit = 'y'\ndate = 'z'\n"
		testutil.WriteFile(t, root, ".strata/"+LockFile, lock)
		if gone, err := Tidy(in); err == nil || !strings.Contains(err.Error(), "not a module name") {
			t.Errorf("Tidy accepted the name %q: %v %v", name, gone, err)
		}
		if _, _, err := syncPool(t, root, true); err == nil {
			t.Errorf("Sync accepted the name %q", name)
		}
		for _, kept := range []string{"victim/keep.txt", "home/knowledge/own/mine.md", "home/.strata/cache/modules/pool/knowledge/ops/a.md"} {
			if _, err := os.Stat(filepath.Join(inst.Root, filepath.FromSlash(kept))); err != nil {
				t.Errorf("the name %q deleted %s", name, kept)
			}
		}
		if raw, err := os.ReadFile(filepath.Join(root, ".strata", LockFile)); err != nil || string(raw) != lock {
			t.Errorf("the name %q: the lock file was rewritten: %s %v", name, raw, err)
		}
	}
}

// A link in place of the cache, or of the lock file, would send deletes and
// writes to where it points.
func TestLinksCannotRedirectTheCache(t *testing.T) {
	t.Parallel()
	for link, target := range map[string]string{
		".strata/cache/modules": "../../knowledge",
		".strata/cache":         "../outer",
		".strata/" + LockFile:   "../other.toml",
	} {
		inst, _ := pair(t, opsExport)
		testutil.WriteFile(t, inst.Root, "knowledge/own/mine.md", "mine")
		testutil.WriteFile(t, inst.Root, "outer/modules/own/mine.md", "mine")
		testutil.WriteFile(t, inst.Root, "other.toml", "[tool]\nkey = 'mine'\n")
		at := filepath.Join(inst.Root, filepath.FromSlash(link))
		if err := os.MkdirAll(filepath.Dir(at), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, at); err != nil {
			t.Fatal(err)
		}
		if gone, err := Tidy(inst); err == nil {
			t.Errorf("%s is a link, but Tidy removed %v", link, gone)
		}
		if _, _, err := syncPool(t, inst.Root, false); err == nil {
			t.Errorf("%s is a link, but Sync went on", link)
		}
		for name, want := range map[string]string{"knowledge/own/mine.md": "mine", "outer/modules/own/mine.md": "mine", "other.toml": "[tool]\nkey = 'mine'\n"} {
			if got, err := os.ReadFile(filepath.Join(inst.Root, filepath.FromSlash(name))); err != nil || string(got) != want {
				t.Errorf("%s is a link: %s = %q %v", link, name, got, err)
			}
		}
	}
}

// Links inside the cache are removed, never followed.
func TestLinksInTheCopyAreNotFollowed(t *testing.T) {
	t.Parallel()
	for _, link := range []string{"pool", "old", "pool/knowledge", "pool/knowledge/ops", "pool/knowledge/ops/a.md"} {
		inst, _ := pair(t, opsExport)
		if _, _, err := syncPool(t, inst.Root, false); err != nil {
			t.Fatal(err)
		}
		testutil.WriteFile(t, inst.Root, "own/ops/a.md", "mine")
		testutil.WriteFile(t, inst.Root, "own/mine.md", "mine")
		target := filepath.Join(inst.Root, "own")
		switch filepath.Base(link) {
		case "ops":
			target = filepath.Join(target, "ops")
		case "a.md":
			target = filepath.Join(target, "ops", "a.md")
		}
		at := filepath.Join(Dir(inst, ""), filepath.FromSlash(link))
		if err := os.RemoveAll(at); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, at); err != nil {
			t.Fatal(err)
		}
		if _, err := Tidy(inst); err != nil {
			t.Errorf("%s: tidy: %v", link, err)
		}
		if _, res, err := syncPool(t, inst.Root, false); err != nil || res.Files != 3 {
			t.Errorf("%s: sync: %+v %v", link, res, err)
		}
		if raw, err := os.ReadFile(filepath.Join(Dir(inst, "pool"), "knowledge", "ops", "a.md")); err != nil || string(raw) != "alpha\n" {
			t.Errorf("%s: the copy holds %q %v", link, raw, err)
		}
		for _, name := range []string{"own/ops/a.md", "own/mine.md"} {
			if raw, err := os.ReadFile(filepath.Join(inst.Root, filepath.FromSlash(name))); err != nil || string(raw) != "mine" {
				t.Errorf("%s: %s = %q %v", link, name, raw, err)
			}
		}
	}
}

// A note the provider deleted, made private or turned into a link on main is
// withdrawn, also for a consumer pinned to a commit that still has it.
func TestWithdrawnNoteLeavesOldPins(t *testing.T) {
	t.Parallel()
	const note = "knowledge/ops/a.md"
	for how, withdraw := range map[string]func(dir string) error{
		"deleted": func(dir string) error { return os.Remove(filepath.Join(dir, note)) },
		"made private": func(dir string) error {
			if err := os.MkdirAll(filepath.Join(dir, "knowledge", "_private"), 0o750); err != nil {
				return err
			}
			return os.Rename(filepath.Join(dir, note), filepath.Join(dir, "knowledge", "_private", "a.md"))
		},
		"moved out of the export": func(dir string) error {
			return os.Rename(filepath.Join(dir, note), filepath.Join(dir, "knowledge", "a.md"))
		},
		"made a link": func(dir string) error {
			if err := os.Remove(filepath.Join(dir, note)); err != nil {
				return err
			}
			return os.Symlink("empty.md", filepath.Join(dir, note))
		},
	} {
		inst, provider := pair(t, opsExport)
		if _, _, err := syncPool(t, inst.Root, false); err != nil {
			t.Fatal(err)
		}
		testutil.WriteFile(t, Dir(inst, "pool"), ".strata/index.db", "alpha")
		if err := withdraw(provider); err != nil {
			t.Fatal(err)
		}
		commit(t, provider)
		if st, err := Status(t.Context(), inst); err != nil || !strings.Contains(st[0].Problem, "sync again") {
			t.Errorf("%s: status: %+v %v", how, st, err)
		}
		if _, res, err := syncPool(t, inst.Root, false); err != nil || res.Files != 2 || res.Moved || strings.Contains(copied(t, inst), "alpha") {
			t.Errorf("%s: the old pin still hands it out: %+v %v", how, res, err)
		}
		if st, err := Status(t.Context(), inst); err != nil || st[0].Problem != "" || st[0].Files != 2 {
			t.Errorf("%s: status after the sync: %+v %v", how, st, err)
		}
		if err := os.RemoveAll(Dir(inst, "")); err != nil {
			t.Fatal(err)
		}
		if _, res, err := syncPool(t, inst.Root, false); err != nil || res.Files != 2 || strings.Contains(copied(t, inst), "alpha") {
			t.Errorf("%s: an empty cache got it from the old pin: %+v %v", how, res, err)
		}
	}
}

// When a moved pin changes a note, its old text must not stay in the index;
// when it only adds notes, the index is kept.
func TestMovedPinAndTheIndex(t *testing.T) {
	t.Parallel()
	inst, provider := pair(t, opsExport)
	if _, _, err := syncPool(t, inst.Root, false); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, Dir(inst, "pool"), ".strata/index.db", "alpha")
	testutil.WriteFile(t, provider, "knowledge/ops/new.md", "new\n")
	commit(t, provider)
	if _, res, err := syncPool(t, inst.Root, true); err != nil || res.Changed != 1 || !strings.Contains(copied(t, inst), "index.db") {
		t.Errorf("a note added: %+v %v", res, err)
	}
	testutil.WriteFile(t, provider, "knowledge/ops/a.md", "cleaned\n")
	commit(t, provider)
	if _, res, err := syncPool(t, inst.Root, true); err != nil || res.Changed != 1 || strings.Contains(copied(t, inst), "alpha") {
		t.Errorf("a note cleaned: %+v %v", res, err)
	}
}

// interrupted is what a sync leaves when it stops halfway through deleting a
// copy: the note is gone, but the index that still has its text is not.
func interrupted(t *testing.T) (inst *config.Instance, provider string) {
	t.Helper()
	inst, provider = pair(t, opsExport)
	if _, _, err := syncPool(t, inst.Root, false); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, Dir(inst, "pool"), ".strata/index.db", "alpha")
	if err := os.Remove(filepath.Join(Dir(inst, "pool"), "knowledge", "ops", "a.md")); err != nil {
		t.Fatal(err)
	}
	return inst, provider
}

func TestInterruptedSyncLeavesNoTrace(t *testing.T) {
	t.Parallel()
	for how, change := range map[string]func(dir string) error{
		"deleted": func(dir string) error { return os.Remove(filepath.Join(dir, "knowledge", "ops", "a.md")) },
		"cleaned": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "knowledge", "ops", "a.md"), []byte("clean\n"), 0o600)
		},
	} {
		inst, provider := interrupted(t)
		if err := change(provider); err != nil {
			t.Fatal(err)
		}
		commit(t, provider)
		if _, res, err := syncPool(t, inst.Root, true); err != nil || strings.Contains(copied(t, inst), "alpha") {
			t.Errorf("%s: the index still has the old text: %+v %v", how, res, err)
		}
	}
	// A delete that fails halfway leaves a copy that Open refuses.
	inst, _ := pair(t, opsExport)
	if _, _, err := syncPool(t, inst.Root, false); err != nil {
		t.Fatal(err)
	}
	ops := filepath.Join(Dir(inst, "pool"), "knowledge", "ops")
	if err := os.Chmod(ops, 0o500); err != nil {
		t.Fatal(err)
	}
	c, err := openCache(inst)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	err = c.discard("pool")
	if _, openErr := Open(inst, "pool"); openErr == nil {
		t.Errorf("a half-deleted copy still opens (discard: %v)", err)
	}
	if err := os.Chmod(ops, 0o700); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, res, err := syncPool(t, inst.Root, false); err != nil || res.Files != 3 {
		t.Errorf("the next sync: %+v %v", res, err)
	}
}

// The copy's own .strata holds only plain files that Sync or the index made.
func TestLinksBesideTheIndex(t *testing.T) {
	t.Parallel()
	for name, link := range map[string]func(old, at string) error{
		config.File: os.Link, "index.db": os.Symlink, markerFile: os.Link,
	} {
		inst, _ := pair(t, opsExport)
		if _, _, err := syncPool(t, inst.Root, false); err != nil {
			t.Fatal(err)
		}
		at := filepath.Join(Dir(inst, "pool"), ".strata", name)
		body, err := os.ReadFile(at)
		if err != nil {
			body = []byte("mine")
		}
		body = append(body, '\n')
		testutil.WriteFile(t, inst.Root, "own.txt", string(body))
		if err := os.RemoveAll(at); err != nil {
			t.Fatal(err)
		}
		if err := link(filepath.Join(inst.Root, "own.txt"), at); err != nil {
			t.Fatal(err)
		}
		if _, _, err := syncPool(t, inst.Root, false); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if raw, err := os.ReadFile(filepath.Join(inst.Root, "own.txt")); err != nil || !bytes.Equal(raw, body) {
			t.Errorf("%s: the sync wrote through the link: %q %v", name, raw, err)
		}
		if fi, err := os.Lstat(at); err == nil && !fi.Mode().IsRegular() {
			t.Errorf("%s: the link is still there", name)
		}
	}
}

// Where names ignore case, .Strata is the copy's own .strata.
func TestStrataDirectoryIsNeverExported(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{".strata", ".Strata", ".STRATA/notes"} {
		cfg := config.Default()
		cfg.Paths.Knowledge, cfg.Export.Paths = dir, []string{dir + "/**"}
		if exported(cfg, dir+"/ops/a.md") {
			t.Errorf("%s is exported", dir)
		}
	}
}

// gitOut runs git in dir with stdin and returns its output.
func gitOut(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitenv.Clean(os.Environ())
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// The provider's git configuration must neither run a program nor get text into
// the lock: with log.showSignature, git show calls gpg.program on a signed commit.
func TestProviderGitConfigRunsNothing(t *testing.T) {
	t.Parallel()
	inst, provider := pair(t, opsExport)
	raw := gitOut(t, provider, "", "cat-file", "commit", "main")
	head, msg, _ := strings.Cut(raw, "\n\n")
	signed := head + "\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n made-up\n -----END PGP SIGNATURE-----\n\n" + msg + "\n"
	gitOut(t, provider, "", "update-ref", "refs/heads/main", gitOut(t, provider, signed, "hash-object", "-t", "commit", "-w", "--stdin"))
	ran := filepath.Join(t.TempDir(), "ran")
	program := filepath.Join(t.TempDir(), "gpg.sh")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho made-up output\ntouch '"+ran+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	gitOut(t, provider, "", "config", "log.showSignature", "true")
	gitOut(t, provider, "", "config", "gpg.program", program)
	gitOut(t, provider, "", "config", "i18n.logOutputEncoding", "UTF-16")
	gitOut(t, provider, "", "show", "-s", "main")
	if err := os.Remove(ran); err != nil {
		t.Fatalf("the trap does not work, so this test proves nothing: %v", err)
	}
	_, res, err := syncPool(t, inst.Root, false)
	if err != nil || !regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`).MatchString(res.Pin.Date) {
		t.Errorf("sync: %+v %v", res, err)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("a sync ran the provider's gpg.program: %v", err)
	}
}

// A replace ref puts the text of an unexported note in place of an exported one.
func TestReplaceRefsAreIgnored(t *testing.T) {
	t.Parallel()
	inst, provider := pair(t, opsExport)
	testutil.WriteFile(t, provider, "knowledge/people/b.md", "names a person\n")
	commit(t, provider)
	gitOut(t, provider, "", "replace", gitOut(t, provider, "", "rev-parse", "main:knowledge/ops/a.md"), gitOut(t, provider, "", "rev-parse", "main:knowledge/people/b.md"))
	if gitOut(t, provider, "", "show", "main:knowledge/ops/a.md") != "names a person" {
		t.Fatal("the replace ref does not work, so this test proves nothing")
	}
	inst, _, err := syncPool(t, inst.Root, false)
	if got := copied(t, inst); err != nil || strings.Contains(got, "names a person") || !strings.Contains(got, "alpha") {
		t.Errorf("replaced text was copied: %v", err)
	}
}

// A branch name as the pin would follow the provider without --update.
func TestPinIsAFullCommitID(t *testing.T) {
	t.Parallel()
	inst, provider := pair(t, opsExport)
	for _, id := range []string{"", "main", "abc1234", strings.Repeat("A", 40), strings.Repeat("0", 41)} {
		if err := writeLock(inst, map[string]Pin{"pool": {Path: provider, Commit: id}}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := syncPool(t, inst.Root, false); fail.CodeOf(err) != fail.Usage || !strings.Contains(err.Error(), "not a full commit id") {
			t.Errorf("pin %q: %v", id, err)
		}
	}
}

// A tag's id, or a ref named like an id, is no pin.
func TestPinIsNotARef(t *testing.T) {
	t.Parallel()
	inst, provider := pair(t, opsExport)
	named := strings.Repeat("ab", 32)
	gitOut(t, provider, "", "branch", named)
	gitOut(t, provider, "", "-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "tag.gpgSign=false", "tag", "-a", "-m", "tag text", "v1")
	for _, id := range []string{named, gitOut(t, provider, "", "rev-parse", "refs/tags/v1")} {
		if err := writeLock(inst, map[string]Pin{"pool": {Path: provider, Commit: id}}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := syncPool(t, inst.Root, false); err == nil || !strings.Contains(err.Error(), "is not in the provider's main") {
			t.Errorf("pin %s: %v", Short(id), err)
		}
	}
}

// Marking a note sensitive withdraws it, from older pins too, also when its
// frontmatter is broken. The word elsewhere, or a false, does not.
func TestSensitiveNotesStay(t *testing.T) {
	t.Parallel()
	inst, provider := pair(t, opsExport)
	if _, res, err := syncPool(t, inst.Root, false); err != nil || res.Files != 3 {
		t.Fatalf("sync: %+v %v", res, err)
	}
	for name, body := range map[string]string{
		"a.md":       "---\nid: a\nsensitive: true\n---\nalpha\n",
		"yes.md":     "---\nid: yes\nsensitive: 'yes'\n---\nzebra one\n",
		"broken.md":  "---\nid: [\nSensitive: true\n---\nzebra two\n",
		"case.md":    "---\nid: case\nSENSITIVE: true\n---\nzebra three\n",
		"nested.md":  "---\nid: nested\nmeta: {sensitive: true}\n---\nzebra four\n",
		"key.md":     "---\nid: key\n? sensitive\n: true\n---\nzebra five\n",
		"open.md":    "---\nid: open\nsensitive: true\nzebra six\n",
		"blank.md":   "\n ---\nid: blank\nsensitive: true\n---\nzebra seven\n",
		"cr.md":      "---\rid: cr\rsensitive: true\r---\rzebra eight\r",
		"no.md":      "---\nid: no\ntitle: Case-sensitive names\nsensitive: false\n---\nplain one\n",
		"in-text.md": "---\nid: in-text\n---\nsensitive: true\n",
	} {
		testutil.WriteFile(t, provider, "knowledge/ops/"+name, body)
	}
	commit(t, provider)
	if st, err := Status(t.Context(), inst); err != nil || !strings.Contains(st[0].Problem, "removed or moved notes") {
		t.Errorf("status: %+v %v", st, err)
	}
	if _, res, err := syncPool(t, inst.Root, false); err != nil || res.Files != 2 || strings.Contains(copied(t, inst), "alpha") {
		t.Errorf("the old pin still hands the note out: %+v %v", res, err)
	}
	_, res, err := syncPool(t, inst.Root, true)
	if got := copied(t, inst); err != nil || res.Files != 4 || strings.Contains(got, "zebra") || strings.Contains(got, "alpha") {
		t.Errorf("update: %+v %v", res, err)
	}
}

// The provider's other settings are not the consumer's to read, and one that
// this engine does not accept does not withdraw an export.
func TestProviderSettingsStayThere(t *testing.T) {
	t.Parallel()
	const odd = "[scripts]\ndefault_runtime = \"zebra\"\n"
	for name, tc := range map[string]struct {
		conf string
		ok   bool
	}{
		"no export":     {conf: odd},
		"not toml":      {conf: "zebra = [\n"},
		"a wrong type":  {conf: "[export]\npaths = \"zebra\"\n"},
		"too wide":      {conf: "[export]\npaths = [\"**\", \"zebra/**\"]\n"},
		"not a glob":    {conf: "[export]\npaths = [\"knowledge/ops/**\", \"knowledge/[zebra\"]\n"},
		"elsewhere":     {conf: "[paths]\nknowledge = \"knowledge/_zebra\"\n[export]\npaths = [\"knowledge/ops/**\"]\n"},
		"other setting": {conf: odd + opsExport, ok: true},
	} {
		inst, _ := pair(t, tc.conf)
		_, _, err := syncPool(t, inst.Root, false)
		if (err == nil) != tc.ok || (err != nil && strings.Contains(err.Error(), "zebra")) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCopyFollowsTheConsumersSearch(t *testing.T) {
	t.Parallel()
	inst, provider := pair(t, opsExport)
	testutil.WriteFile(t, inst.Root, ".strata/config.toml", "[search]\ndense = \"off\"\n[[modules]]\nname = \"pool\"\npath = \""+provider+"\"\n")
	inst, _, err := syncPool(t, inst.Root, false)
	if err != nil {
		t.Fatal(err)
	}
	if m, err := Open(inst, "pool"); err != nil || m.Inst.Config.Search.Dense != "off" || m.Inst.Config.Search.DriftCheck {
		t.Errorf("open: %+v %v", m, err)
	}
}

func TestSensitive(t *testing.T) {
	t.Parallel()
	const fm = "---\nid: x\n"
	for text, want := range map[string]bool{
		// Marked, however it is written.
		fm + "sensitive: true\n---\n":                       true,
		fm + "Sensitive: false until 2020, now true\n---\n": true,
		fm + "sensitive:\n---\n":                            true,
		fm + "meta: [sensitive: true]\n---\n":               true,
		fm + "meta:\n  - deep: {SENSITIVE: 1}\n---\n":       true,
		fm + "\"S\\x65nsitive\": true\n---\n":               true,
		fm + "? sensitive\n: true\n---\n":                   true,
		fm + "&k sensitive: true\n---\n":                    true,
		fm + "!!str sensitive: true\n---\n":                 true,
		"---\r\nid: x\r\nsensitive: true\r\n---\r\n":        true,
		"\xef\xbb\xbf---\nid: x\nsensitive: true\n---\n":    true,
		// Unreadable or missing frontmatter: the word is enough.
		fm + "title: a: b\nsensitive = true\n---\n":      true,
		fm + "sensitive true\n---\n":                     true,
		fm + "sensitive: true\n":                         true,
		"---\rid: x\rsensitive: true\r---\r":             true,
		"<!-- c -->\n---\nid: x\nsensitive: true\n---\n": true,
		"---\n---\n---\nsensitive: true\n---\n":          true,
		"\xc2\xa0---\nid: x\nsensitive: true\n---\n":     true,
		// Not marked.
		fm + "sensitive: false\n---\n":                                   false,
		fm + "title: \"Case sensitive: file names\"\n---\n":              false,
		fm + "summary: 'Which data is sensitive: names'\n---\ntext\n":    false,
		fm + "tags: [case-sensitive, sensitive]\n---\nsensitive: true\n": false,
		"plain text\n": false,
	} {
		if got := sensitive(blob{path: "knowledge/a.md", body: []byte(text)}); got != want {
			t.Errorf("sensitive(%q) = %v", text, got)
		}
	}
}

func TestLiveRegistrationAndScope(t *testing.T) {
	t.Parallel()
	inst, src := pair(t, opsExport)
	decl := config.Module{Name: "current", Live: true, Path: src, Paths: []string{"knowledge/ops/a*.md"}}
	if err := Register(inst, decl); err != nil {
		t.Fatal(err)
	}
	if err := Register(inst, decl); err == nil {
		t.Fatal("accepted duplicate")
	}
	inst, err := config.Open(inst.Root, "")
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, src, "knowledge/ops/also.md", "---\nsensitive: true\n---\nprivate\n")
	testutil.WriteFile(t, src, "knowledge/ops/a.md", "uncommitted\n")
	testutil.WriteFile(t, src, "knowledge/_private/a.md", "private\n")
	testutil.WriteFile(t, src, "knowledge/other/a.md", "not exported\n")
	m, err := Open(inst, decl.Name)
	if err != nil {
		t.Fatal(err)
	}
	if m.Label() != "current (live)" {
		t.Fatal(m.Label())
	}
	ix, _, err := m.OpenIndex(t.Context(), index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	notes := ix.LiveNotes()
	if len(notes) != 1 || string(notes["knowledge/ops/a.md"]) != "uncommitted\n" {
		t.Fatal(notes)
	}
	if _, err := Sync(t.Context(), inst, decl, true); err == nil {
		t.Fatal("live module accepted sync")
	}
	testutil.WriteFile(t, src, ".strata/config.toml", "")
	reopened, err := Open(inst, decl.Name)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.liveNotes(); err != nil || len(got) != 0 {
		t.Fatal("withdrawn exports", got, err)
	}
}

func TestDirectIndexAndOfflineStatus(t *testing.T) {
	t.Parallel()
	inst, src := pair(t, "")
	decl := &inst.Config.Modules[0]
	decl.Live, decl.Direct = true, true
	m, err := Open(inst, decl.Name)
	if err != nil {
		t.Fatal(err)
	}
	ix, _, err := m.OpenIndex(t.Context(), index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	if ix.Instance().Root != src || ix.LiveNotes() != nil {
		t.Fatal("expected provider index")
	}
	decl.Path = filepath.Join(src, "missing")
	states, err := Status(t.Context(), inst)
	if err != nil || len(states) != 1 || !states[0].Direct || states[0].Problem == "" {
		t.Fatal(states, err)
	}
}

func TestModuleIndexDir(t *testing.T) {
	inst, _ := pair(t, "")
	decl := &inst.Config.Modules[0]
	decl.Live, decl.Direct, decl.Path = true, true, testutil.CopyFixture(t, "instance-basic")
	m, err := Open(inst, decl.Name)
	if err != nil {
		t.Fatal(err)
	}
	query, err := search.Parse("deploy")
	if err != nil {
		t.Fatal(err)
	}
	hits := func() []string {
		t.Helper()
		ix, stats, err := m.OpenIndex(t.Context(), index.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ix.Close() }()
		if ix.Instance().Root != decl.Path || stats.Added == 0 {
			t.Fatal("wrong root or refresh skipped")
		}
		res, err := search.New(ix).Search(t.Context(), search.Request{Query: query, Raw: "deploy", Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, h := range res.Hits {
			ids = append(ids, h.ID)
		}
		return ids
	}
	base := t.TempDir()
	t.Setenv("STRATA_MODULE_INDEX_DIR", base)
	got := hits()
	dir, err := m.indexDir(base)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{index.DBFile, index.LockFile} {
		if _, err := os.Stat(filepath.Join(dir, filepath.Base(file))); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(m.Inst.Path(file)); !os.IsNotExist(err) {
			t.Fatalf("provider file %s: %v", file, err)
		}
	}
	t.Setenv("STRATA_MODULE_INDEX_DIR", "")
	if want := hits(); len(want) == 0 || !slices.Equal(got, want) {
		t.Fatalf("redirected %v, default %v", got, want)
	}
}

func TestSnapshotIndexDir(t *testing.T) {
	t.Setenv("STRATA_MODULE_INDEX_DIR", t.TempDir())
	inst, _ := pair(t, opsExport)
	inst, _, err := syncPool(t, inst.Root, true)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Open(inst, "pool")
	if err != nil {
		t.Fatal(err)
	}
	ix, _, err := m.OpenIndex(t.Context(), index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ix.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.Inst.Path(index.DBFile)); !os.IsNotExist(err) {
		t.Fatal("indexed in snapshot")
	}
	t.Setenv("STRATA_MODULE_INDEX_DIR", "relative")
	if _, _, err := m.OpenIndex(t.Context(), index.Options{}); err == nil {
		t.Fatal("unsafe fallback")
	}
}
