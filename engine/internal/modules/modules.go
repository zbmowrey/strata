// Package modules reads another repository's Strata notes as a module
// (docs/spec/15-modules.md). The consumer declares the module and pins a
// commit; the provider lists what it exports. `Sync` copies the exported
// files of the pinned commit out of the provider's git objects into
// .strata/cache/modules/<name>/, an ordinary instance with its own index.
// Nothing is ever written in the provider, and a file the provider does not
// export never reaches the consumer's disk.
package modules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
)

// Local names the home instance in a module selection; All is every module.
const (
	Local = config.ModuleLocal
	All   = config.ModuleAll
)

// LockFile records each module's pinned commit. It is tracked by git.
const LockFile = "modules.lock"

// markerFile, in a copy's .strata/, says which commit and exports it holds.
const markerFile = "module.json"

// Pin is one module's entry in the lock file. It counts only for the path it
// was made from: a module pointed at another repository has no pin yet.
type Pin struct {
	Path   string `toml:"path" json:"-"`
	Commit string `toml:"commit" json:"commit"`
	Date   string `toml:"date" json:"date"` // the commit's date, YYYY-MM-DD
}

// commitRE is a full commit id. A branch name in the lock would move the pin
// with every commit of the provider.
var commitRE = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// Module is a synced module, ready to open.
type Module struct {
	Direct bool
	only   []string
	Live   bool
	Inst   *config.Instance // the copy
	Name   string
	Pin    Pin
}

// Label names the module and its pin: "pool @ 5bbb638 (2026-12-21)".
func (m *Module) Label() string {
	if m.Live {
		return m.Name + " (live)"
	}
	return fmt.Sprintf("%s @ %s (%s)", m.Name, Short(m.Pin.Commit), m.Pin.Date)
}

// Short abbreviates a commit id.
func Short(commit string) string { return commit[:min(7, len(commit))] }

// Find returns the declared module called name.
func Find(inst *config.Instance, name string) (config.Module, bool) {
	for _, m := range inst.Config.Modules {
		if m.Name == name {
			return m, true
		}
	}
	return config.Module{}, false
}

// SplitID splits "<module>:<id>" when the prefix is a declared module.
func SplitID(inst *config.Instance, id string) (m config.Module, rest string, ok bool) {
	name, rest, found := strings.Cut(id, ":")
	if !found || rest == "" {
		return config.Module{}, "", false
	}
	m, ok = Find(inst, name)
	return m, rest, ok
}

// Select resolves the names given to --module, in order and without
// duplicates; All stands for every declared module.
func Select(inst *config.Instance, names []string) ([]string, error) {
	declared := make([]string, 0, len(inst.Config.Modules))
	for _, m := range inst.Config.Modules {
		declared = append(declared, m.Name)
	}
	var out []string
	for _, n := range names {
		add := []string{n}
		switch {
		case n == All:
			add = declared
		case n != Local && !slices.Contains(declared, n):
			return nil, fail.New(fail.Usage, "declared modules: "+orNone(declared)+" (add one under [[modules]] in .strata/config.toml)", "no module %q", n)
		}
		for _, a := range add {
			if !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	if len(out) == 0 {
		return nil, fail.New(fail.Usage, "add one under [[modules]] in .strata/config.toml", "this instance declares no modules")
	}
	return out, nil
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// Dir is where a module's copy lives (git-ignored, rebuilt by Sync).
func Dir(inst *config.Instance, name string) string {
	return inst.Path(config.Dir, "cache", "modules", name)
}

// ErrNotSynced identifies snapshots that need a sync before use.
var ErrNotSynced = errors.New("not synced")

// Open resolves a trusted local checkout or a pinned snapshot.
func Open(inst *config.Instance, name string) (*Module, error) {
	decl, _ := Find(inst, name)
	if decl.Live {
		return openLive(inst, decl)
	}
	pins, err := ReadLock(inst)
	if err != nil {
		return nil, err
	}
	pin := pins[name]
	if mk, have := readMarker(inst, name); !have || !mk.current(decl, pin) {
		return nil, fail.New(fail.Usage, "run `strata modules sync "+name+"`", "module %s is %w", name, ErrNotSynced)
	}
	copied, err := config.Open(Dir(inst, name), "")
	if err != nil {
		return nil, fmt.Errorf("module %s: %w", name, err)
	}
	// Search by meaning is the consumer's choice. A note's sources are in the
	// provider, so the copy cannot tell whether one drifted.
	copied.Config.Search.Dense = inst.Config.Search.Dense
	copied.Config.Search.DriftCheck = false
	return &Module{Name: name, Pin: pin, Inst: copied}, nil
}

// openLive opens a live or direct module's own checkout.
func openLive(inst *config.Instance, decl config.Module) (*Module, error) {
	src, err := config.Open(providerRoot(inst, decl.Path), "")
	if errors.Is(err, config.ErrMissingConfig) {
		err = fail.Wrap(fail.NotInstance, "check `strata modules status` and restore the registered checkout or correct its path", err)
	}
	if err != nil {
		return nil, fmt.Errorf("live module %s: %w", decl.Name, err)
	}
	if decl.Direct {
		return &Module{Name: decl.Name, Inst: src, Live: true, Direct: true}, nil
	}
	return liveModule(src, decl), nil
}

// ReadLock loads the pins (empty when there is no lock file). The file is
// tracked by git, so its names are checked like declared ones: they become
// directories that Sync and Tidy delete.
func ReadLock(inst *config.Instance) (map[string]Pin, error) {
	pins := map[string]Pin{}
	file := inst.Path(config.Dir, LockFile)
	if fi, err := os.Lstat(file); err == nil && !fi.Mode().IsRegular() {
		return nil, fail.New(fail.Usage, "delete it, then `strata modules sync`", ".strata/%s is not a regular file", LockFile)
	}
	raw, err := os.ReadFile(file) //nolint:gosec // G304: the instance's own lock file
	if errors.Is(err, os.ErrNotExist) {
		return pins, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", LockFile, err)
	}
	if err := toml.Unmarshal(raw, &pins); err != nil {
		return nil, fail.Wrap(fail.Runtime, "fix or delete .strata/"+LockFile+", then `strata modules sync`", err)
	}
	for _, name := range slices.Sorted(maps.Keys(pins)) {
		if !config.IsModuleName(name) {
			return nil, fail.New(fail.Usage, "remove that entry from .strata/"+LockFile+", then `strata modules sync`", "%s: %q is not a module name", LockFile, name)
		}
		if !commitRE.MatchString(pins[name].Commit) {
			return nil, fail.New(fail.Usage, "remove that entry from .strata/"+LockFile+", then `strata modules sync`", "%s: the commit of %q is not a full commit id", LockFile, name)
		}
	}
	return pins, nil
}

func writeLock(inst *config.Instance, pins map[string]Pin) error {
	raw, err := toml.Marshal(pins)
	if err != nil {
		return fmt.Errorf("encode %s: %w", LockFile, err)
	}
	head := "# Pinned module commits, written by `strata modules sync`. Commit this file.\n"
	if err := fsutil.WriteAtomic(inst.Path(config.Dir, LockFile), append([]byte(head), raw...), 0o600); err != nil {
		return fmt.Errorf("write the pins: %w", err)
	}
	return nil
}

// marker describes what a copy holds and the rules that chose it.
type marker struct {
	Path      string   `json:"path"`
	Commit    string   `json:"commit"`
	Knowledge string   `json:"knowledge"`  // the provider's knowledge directory
	Export    []string `json:"export"`     // what the provider's main exports
	PinExport []string `json:"pin_export"` // what the pinned commit itself exported
	Paths     []string `json:"paths"`      // the consumer's own narrowing
	Files     []string `json:"files"`      // the copied notes, sorted
}

// current reports whether the copy is the one the declaration and pin ask for.
func (mk marker) current(m config.Module, pin Pin) bool {
	return mk.Path == m.Path && pin.Path == m.Path && mk.Commit == pin.Commit && slices.Equal(mk.Paths, m.Paths)
}

// sameRules reports whether two copies were chosen by the same rules, so that
// one can be turned into the other in place.
func (mk marker) sameRules(o marker) bool {
	return mk.Path == o.Path && mk.Knowledge == o.Knowledge && slices.Equal(mk.Export, o.Export) &&
		slices.Equal(mk.PinExport, o.PinExport) && slices.Equal(mk.Paths, o.Paths)
}

func readMarker(inst *config.Instance, name string) (marker, bool) {
	var m marker
	if plainDirs(inst, name, config.Dir) != nil {
		return marker{}, false
	}
	raw, err := os.ReadFile(filepath.Join(Dir(inst, name), config.Dir, markerFile))
	if err != nil || json.Unmarshal(raw, &m) != nil {
		return marker{}, false
	}
	return m, true
}

// State is one module's status line.
type State struct {
	Direct  bool   `json:"direct,omitempty"`
	Live    bool   `json:"live,omitempty"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Pin     Pin    `json:"pin"`
	Problem string `json:"problem,omitempty"` // why it cannot be used or checked
	Files   int    `json:"files"`
	Behind  int    `json:"behind"` // commits on the provider's main that the pin lacks
}

// Status reports every declared module: its pin, how far the pin is behind
// the provider's main, and what stops it from being used.
func Status(ctx context.Context, inst *config.Instance) ([]State, error) {
	pins, err := ReadLock(inst)
	if err != nil {
		return nil, err
	}
	out := make([]State, 0, len(inst.Config.Modules))
	for _, m := range inst.Config.Modules {
		st := State{Name: m.Name, Path: m.Path, Live: m.Live, Direct: m.Direct}
		if m.Live {
			if _, err := Open(inst, m.Name); err != nil {
				st.Problem = err.Error()
			}
			out = append(out, st)
			continue
		}
		mk, have := readMarker(inst, m.Name)
		p := provider{root: providerRoot(inst, m.Path)}
		tip, tipErr := p.commit(ctx, mainBranch)
		if have && mk.current(m, pins[m.Name]) {
			st.Pin, st.Files = pins[m.Name], len(mk.Files)
		} else {
			have = false
		}
		switch {
		case !have:
			st.Problem = "not synced"
		case tipErr != nil:
			st.Problem = "provider not readable here; the copy still works"
		default:
			st.Problem = p.withdrawn(ctx, tip, mk)
			st.Behind = p.behind(ctx, st.Pin.Commit, tip)
		}
		out = append(out, st)
	}
	return out, nil
}

// withdrawn says why the provider would no longer hand out the copy that mk
// describes ("" when it still would).
func (p provider) withdrawn(ctx context.Context, tip string, mk marker) string {
	if !p.contains(ctx, tip, mk.Commit) {
		return "the pinned commit is no longer in the provider's main: sync again"
	}
	now, then, err := p.consent(ctx, tip, mk.Commit, "")
	if err != nil || !slices.Equal(now.Export.Paths, mk.Export) {
		return "the provider changed its exports: sync again"
	}
	files, err := p.granted(ctx, tip, mk.Commit, mk.Paths, now, then)
	if err != nil || !slices.Equal(paths(files), mk.Files) {
		return "the provider removed or moved notes that this copy has: sync again"
	}
	return ""
}

// Register adds a declaration without reading the provider or changing pins.
// Append only the new table so hand-written comments and unknown keys survive.
func Register(inst *config.Instance, m config.Module) error {
	lock, err := fsutil.TryLock(inst.Path(config.Dir, "knowledge.lock"))
	if err != nil {
		return fmt.Errorf("lock configuration: %w", err)
	}
	defer func() { _ = lock.Unlock() }()
	file := inst.Path(config.Dir, config.File)
	root, err := os.OpenRoot(inst.Path(config.Dir))
	if err != nil {
		return fmt.Errorf("open metadata directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(config.File)
	if err != nil {
		return fmt.Errorf("inspect config: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("expected a regular config file")
	}
	raw, err := root.ReadFile(config.File)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	block, err := toml.Marshal(map[string][]config.Module{"modules": {m}})
	if err != nil {
		return fmt.Errorf("encode module: %w", err)
	}
	next := append(append(raw, '\n'), block...)
	if _, _, err := config.Parse(next); err != nil {
		return fail.New(fail.Usage, "check the module name, path and include globs", "%v", err)
	}
	return fsutil.WriteAtomic(file, next, info.Mode().Perm())
}
