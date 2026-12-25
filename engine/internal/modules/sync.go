package modules

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/pelletier/go-toml/v2"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/gitenv"
)

// Synced reports what Sync did for one module.
type Synced struct {
	Name    string `json:"name"`
	Pin     Pin    `json:"pin"`
	Files   int    `json:"files"`
	Changed int    `json:"changed"` // files written or removed in the copy
	Moved   bool   `json:"moved"`   // the pin is new or moved
}

// provider reads another repository through git objects only.
type provider struct{ root string }

// mainBranch is the one branch consent is read from and pins follow. It is
// not configurable: a consumer that could name another ref could choose an old
// commit that still grants what was withdrawn.
const mainBranch = "refs/heads/main"

// Sync brings one declared module's copy to its pinned commit. A module
// without a pin for its path, or any module with update set, is pinned to the
// tip of the provider's main first. A file is copied only when both that tip
// and the pinned commit export it. When the provider withdrew its export, or
// its main no longer contains the pin, the copy and its index are deleted and
// Sync fails.
func Sync(ctx context.Context, inst *config.Instance, m config.Module, update bool) (*Synced, error) {
	pins, err := ReadLock(inst)
	if err != nil {
		return nil, err
	}
	if err := discardForeign(inst, m); err != nil {
		return nil, err
	}
	pin := pins[m.Name]
	p := provider{root: providerRoot(inst, m.Path)}
	tip, err := p.commit(ctx, mainBranch)
	if err != nil {
		return nil, fail.New(fail.Usage, "check the path of [[modules]] "+m.Name+"; it must be a git repository with a main branch", "module %s: no main branch in %s", m.Name, m.Path)
	}
	moved := pin.Path != m.Path || (update && pin.Commit != tip)
	if moved {
		pin = Pin{Path: m.Path, Commit: tip}
	}
	now, then, err := p.consent(ctx, tip, pin.Commit, m.Name)
	if err != nil {
		if rmErr := discard(inst, m.Name); rmErr != nil {
			return nil, rmErr
		}
		return nil, fmt.Errorf("module %s: %w", m.Name, err)
	}
	if pin.Date, err = p.date(ctx, pin.Commit); err != nil {
		return nil, err
	}
	files, err := p.files(ctx, pin.Commit, m.Paths, now, then)
	if err != nil {
		return nil, err
	}
	changed, err := p.copyTo(ctx, inst, m.Name, files, marker{
		Path: m.Path, Commit: pin.Commit, Knowledge: then.Paths.Knowledge,
		Export: now.Export.Paths, PinExport: then.Export.Paths, Paths: m.Paths, Files: len(files),
	})
	if err != nil {
		return nil, fmt.Errorf("module %s: %w", m.Name, err)
	}
	if moved {
		pins[m.Name] = pin
		if err := writeLock(inst, pins); err != nil {
			return nil, err
		}
	}
	return &Synced{Name: m.Name, Pin: pin, Files: len(files), Changed: changed, Moved: moved}, nil
}

// consent returns the provider's configuration at its tip and at the pin. Both
// must export something: the tip so that a withdrawal counts, the pin so that
// text cleaned up before the grant stays where it is.
func (p provider) consent(ctx context.Context, tip, pin, name string) (now, then config.Config, err error) {
	if now, err = p.exports(ctx, tip); err != nil {
		return now, then, err
	}
	if !p.contains(ctx, tip, pin) {
		return now, then, fail.New(fail.Usage, "pull that repository, or run `strata modules sync --update "+name+"` to pin its current commit", "pinned commit %s is not in the provider's main", Short(pin))
	}
	then, err = p.exports(ctx, pin)
	return now, then, err
}

// discard deletes a module's copy with its index.
func discard(inst *config.Instance, name string) error {
	if err := os.RemoveAll(Dir(inst, name)); err != nil {
		return fmt.Errorf("remove the copy of module %s: %w", name, err)
	}
	return nil
}

// discardForeign deletes a copy that was made from another path than m's.
func discardForeign(inst *config.Instance, m config.Module) error {
	if mk, have := readMarker(inst, m.Name); have && mk.Path != m.Path {
		return discard(inst, m.Name)
	}
	return nil
}

// Tidy deletes the copies and pins of modules that are no longer declared and
// returns their names.
func Tidy(inst *config.Instance) ([]string, error) {
	pins, err := ReadLock(inst)
	if err != nil {
		return nil, err
	}
	copies, err := os.ReadDir(Dir(inst, ""))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("list the module copies: %w", err)
	}
	names := slices.Collect(maps.Keys(pins))
	for _, c := range copies {
		names = append(names, c.Name())
	}
	slices.Sort(names)
	names = slices.DeleteFunc(slices.Compact(names), func(n string) bool { _, declared := Find(inst, n); return declared })
	stale := false
	for _, n := range names {
		if err := discard(inst, n); err != nil {
			return nil, err
		}
		_, pinned := pins[n]
		stale = stale || pinned
		delete(pins, n)
	}
	if stale {
		return names, writeLock(inst, pins)
	}
	return names, nil
}

// Exports lists the files inst itself would hand to a consumer at ref.
func Exports(ctx context.Context, inst *config.Instance, ref string) ([]string, error) {
	p := provider{root: inst.Root}
	commit, err := p.commit(ctx, ref)
	if err != nil {
		return nil, fail.New(fail.Usage, "pass a commit or branch of this repository with --ref", "no commit %q", ref)
	}
	cfg, err := p.exports(ctx, commit)
	if err != nil {
		return nil, err
	}
	files, err := p.files(ctx, commit, nil, cfg)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.path)
	}
	return out, nil
}

func providerRoot(inst *config.Instance, p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	if filepath.IsAbs(p) {
		return p
	}
	return inst.Path(p)
}

func (p provider) git(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", p.root}, args...)...) //nolint:gosec // G204: fixed git subcommands; refs follow --end-of-options
	cmd.Env = append(gitenv.Clean(os.Environ()), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1")
	cmd.Stdin = stdin
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return out, nil
}

func (p provider) commit(ctx context.Context, ref string) (string, error) {
	out, err := p.git(ctx, nil, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	return strings.TrimSpace(string(out)), err
}

func (p provider) date(ctx context.Context, commit string) (string, error) {
	out, err := p.git(ctx, nil, "show", "-s", "--format=%cs", "--end-of-options", commit)
	return strings.TrimSpace(string(out)), err
}

func (p provider) behind(ctx context.Context, from, to string) int {
	out, err := p.git(ctx, nil, "rev-list", "--count", "--end-of-options", from+".."+to)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

// contains reports whether commit is tip or one of its ancestors.
func (p provider) contains(ctx context.Context, tip, commit string) bool {
	_, err := p.git(ctx, nil, "merge-base", "--is-ancestor", "--end-of-options", commit, tip)
	return err == nil
}

// exports loads the provider's committed configuration and checks that it
// exports something. Absent consent is a refusal, never a default.
func (p provider) exports(ctx context.Context, commit string) (config.Config, error) {
	raw, err := p.git(ctx, nil, "cat-file", "blob", commit+":"+config.Dir+"/"+config.File)
	if err != nil {
		return config.Config{}, fail.New(fail.Usage, "the provider must be a strata instance", "no committed %s/%s", config.Dir, config.File)
	}
	cfg, _, err := config.Parse(raw)
	if err != nil {
		return config.Config{}, fmt.Errorf("provider configuration: %w", err)
	}
	if len(cfg.Export.Paths) == 0 {
		return config.Config{}, fail.New(fail.Usage, "only that repository can allow it: [export] paths in its committed .strata/config.toml", "the provider exports nothing")
	}
	return cfg, nil
}

// blob is one exported file at a commit.
type blob struct{ path, oid string }

// files lists the regular files of a commit that every one of cfgs exports and
// only (the consumer's globs; empty = all) keeps, sorted by path.
func (p provider) files(ctx context.Context, commit string, only []string, cfgs ...config.Config) ([]blob, error) {
	out, err := p.git(ctx, nil, "ls-tree", "-r", "-z", "--full-tree", "--end-of-options", commit)
	if err != nil {
		return nil, err
	}
	var files []blob
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, name, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		// Mode 100644 or 100755: symlinks and submodules are never copied.
		if !ok || len(f) != 3 || !strings.HasPrefix(f[0], "100") || (len(only) > 0 && !matches(only, name)) {
			continue
		}
		if slices.ContainsFunc(cfgs, func(c config.Config) bool { return !exported(c, name) }) {
			continue
		}
		files = append(files, blob{path: name, oid: f[2]})
	}
	slices.SortFunc(files, func(a, b blob) int { return strings.Compare(a.path, b.path) })
	return files, nil
}

// exported reports whether the provider hands out a path: markdown inside its
// knowledge directory that an export glob matches. A directory whose name
// starts with "_" (_private, _inbox, _questions, _hubs, _archive) never
// leaves, whatever the globs say.
func exported(cfg config.Config, name string) bool {
	rel, ok := strings.CutPrefix(name, path.Clean(cfg.Paths.Knowledge)+"/")
	if !ok || path.Ext(name) != ".md" || path.Clean(name) != name || !filepath.IsLocal(filepath.FromSlash(name)) {
		return false
	}
	if strings.HasPrefix(rel, "_") || strings.Contains(rel, "/_") {
		return false
	}
	return matches(cfg.Export.Paths, name)
}

func matches(globs []string, name string) bool {
	return slices.ContainsFunc(globs, func(g string) bool { return doublestar.MatchUnvalidated(g, name) })
}

// copyTo makes a module's copy hold exactly files. While the rules that choose
// them stay the same it rewrites only what differs, so the index and vectors
// survive a move of the pin; otherwise it starts from nothing, so that no trace
// of a file the provider withdrew stays in the index. The marker goes first and
// comes back last: an interrupted sync leaves a copy Open refuses.
func (p provider) copyTo(ctx context.Context, inst *config.Instance, name string, files []blob, mk marker) (int, error) {
	dir := Dir(inst, name)
	markerPath := filepath.Join(dir, config.Dir, markerFile)
	if old, have := readMarker(inst, name); !have || !old.sameRules(mk) {
		if err := discard(inst, name); err != nil {
			return 0, err
		}
	} else if err := os.Remove(markerPath); err != nil {
		return 0, fmt.Errorf("reset the copy: %w", err)
	}
	// The copy gets a configuration of its own, not the provider's: no
	// telemetry, no modules, no gates and no hooks come with it.
	conf, err := toml.Marshal(map[string]any{
		"paths":     map[string]any{"knowledge": mk.Knowledge},
		"telemetry": map[string]any{"enabled": false},
	})
	if err != nil {
		return 0, fmt.Errorf("encode the copy's configuration: %w", err)
	}
	if err := writeFile(filepath.Join(dir, config.Dir, config.File), conf); err != nil {
		return 0, err
	}
	bodies, err := p.read(ctx, files)
	if err != nil {
		return 0, err
	}
	want := make(map[string]bool, len(files))
	for _, f := range files {
		want[filepath.Join(dir, filepath.FromSlash(f.path))] = true
	}
	// Before writing: where names ignore case, Foo.md must go before foo.md comes.
	changed, err := prune(filepath.Join(dir, filepath.FromSlash(mk.Knowledge)), want)
	if err != nil {
		return 0, err
	}
	for i, f := range files {
		dst := filepath.Join(dir, filepath.FromSlash(f.path))
		if have, err := os.ReadFile(dst); err == nil && bytes.Equal(have, bodies[i]) { //nolint:gosec // G304: a path inside the copy (filepath.IsLocal)
			continue
		}
		if err := writeFile(dst, bodies[i]); err != nil {
			return 0, err
		}
		changed++
	}
	raw, err := json.Marshal(mk)
	if err != nil {
		return 0, fmt.Errorf("encode %s: %w", markerFile, err)
	}
	return changed, writeFile(markerPath, raw)
}

// prune removes the files under root that are not wanted.
func prune(root string, want map[string]bool) (int, error) {
	var old []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !want[p] {
			old = append(old, p)
		}
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, fmt.Errorf("list the copy: %w", err)
	}
	for _, p := range old {
		if err := os.Remove(p); err != nil {
			return 0, fmt.Errorf("remove a file no longer exported: %w", err)
		}
	}
	return len(old), nil
}

// read returns the contents of files, in order, from one git process.
func (p provider) read(ctx context.Context, files []blob) ([][]byte, error) {
	var in strings.Builder
	for _, f := range files {
		in.WriteString(f.oid + "\n")
	}
	out, err := p.git(ctx, strings.NewReader(in.String()), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	r := bufio.NewReader(bytes.NewReader(out))
	bodies := make([][]byte, 0, len(files))
	for _, f := range files {
		head, err := r.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f.path, err)
		}
		fields := strings.Fields(head) // "<oid> blob <size>"
		if len(fields) != 3 {
			return nil, fmt.Errorf("read %s: unexpected git answer %q", f.path, strings.TrimSpace(head))
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f.path, err)
		}
		body := make([]byte, size+1) // the content and a newline
		if _, err := io.ReadFull(r, body); err != nil {
			return nil, fmt.Errorf("read %s: %w", f.path, err)
		}
		bodies = append(bodies, body[:size])
	}
	return bodies, nil
}
