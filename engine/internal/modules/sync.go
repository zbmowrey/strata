package modules

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/goccy/go-yaml"
	"github.com/pelletier/go-toml/v2"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/doc"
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
// tip of the provider's main first. A file is copied only when that tip still
// has it and both the tip and the pin export it. When the provider withdrew its
// export, or its main no longer contains the pin, the copy and its index are
// deleted and Sync fails.
func Sync(ctx context.Context, inst *config.Instance, m config.Module, update bool) (*Synced, error) {
	if m.Live {
		return nil, fail.New(fail.Usage, "search the checkout directly", "module %s is live", m.Name)
	}
	pins, err := ReadLock(inst)
	if err != nil {
		return nil, err
	}
	c, err := openCacheFor(inst, m)
	if err != nil {
		return nil, err
	}
	defer c.close()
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
		if rmErr := c.discard(m.Name); rmErr != nil {
			return nil, rmErr
		}
		return nil, fmt.Errorf("module %s: %w", m.Name, err)
	}
	if pin.Date, err = p.usable(ctx, pin.Commit); err != nil {
		return nil, fmt.Errorf("module %s: %w", m.Name, err)
	}
	files, err := p.granted(ctx, tip, pin.Commit, m.Paths, now, then)
	if err != nil {
		return nil, err
	}
	changed, err := copyTo(inst, c, m.Name, files, marker{
		Path: m.Path, Commit: pin.Commit, Knowledge: then.Paths.Knowledge,
		Export: now.Export.Paths, PinExport: then.Export.Paths, Paths: m.Paths, Files: paths(files),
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

// granted lists what the pinned commit hands out today: the files that both
// configurations export and that the provider's main still has under that path.
// A note deleted there, or moved to _private, is withdrawn like an export.
func (p provider) granted(ctx context.Context, tip, pin string, only []string, now, then config.Config) ([]blob, error) {
	current, err := p.files(ctx, tip, only, now)
	if err != nil {
		return nil, err
	}
	still := make(map[string]bool, len(current))
	for _, f := range current {
		still[f.path] = true
	}
	files, err := p.files(ctx, pin, only, now, then)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(files, func(f blob) bool { return !still[f.path] }), nil
}

// Tidy deletes the copies and pins of modules that are no longer declared and
// returns their names.
func Tidy(inst *config.Instance) ([]string, error) {
	pins, err := ReadLock(inst)
	if err != nil {
		return nil, err
	}
	c, err := openCache(inst)
	if err != nil {
		return nil, err
	}
	defer c.close()
	copies, err := fs.ReadDir(c.root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("list the module copies: %w", err)
	}
	names := slices.Collect(maps.Keys(pins))
	for _, d := range copies {
		names = append(names, d.Name())
	}
	slices.Sort(names)
	names = slices.DeleteFunc(slices.Compact(names), func(n string) bool { m, declared := Find(inst, n); return declared && !m.Live })
	stale := false
	for _, n := range names {
		if err := c.discard(n); err != nil {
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
	return paths(files), nil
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

// git runs one git command in the provider. Replace refs and grafts are ignored:
// they would put other text, or other history, in place of what a commit holds.
func (p provider) git(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", p.root}, args...)...) //nolint:gosec // G204: fixed git subcommands; refs follow --end-of-options
	cmd.Env = append(gitenv.Clean(os.Environ()), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE="+os.DevNull)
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

// date returns the commit's date. Without --no-show-signature the provider's
// log.showSignature would run its gpg.program and print into the answer;
// i18n.logOutputEncoding would change the answer's bytes.
func (p provider) date(ctx context.Context, commit string) (string, error) {
	out, err := p.git(ctx, nil, "show", "-s", "--no-show-signature", "--encoding=UTF-8", "--format=%cs", "--end-of-options", commit)
	return strings.TrimSpace(string(out)), err
}

// usable returns the date of a commit whose notes this release can read. The
// copy does not carry the provider's format number, so it is checked here.
func (p provider) usable(ctx context.Context, commit string) (string, error) {
	if raw, err := p.git(ctx, nil, "cat-file", "blob", commit+":"+config.Dir+"/"+config.FormatFile); err == nil {
		if err := config.ParseFormat(raw); err != nil {
			return "", err
		}
	}
	return p.date(ctx, commit)
}

func (p provider) behind(ctx context.Context, from, to string) int {
	out, err := p.git(ctx, nil, "rev-list", "--count", "--end-of-options", from+".."+to)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

// contains reports whether commit is the id of tip or of one of its ancestors:
// not a tag's id, nor a ref whose name looks like an id.
func (p provider) contains(ctx context.Context, tip, commit string) bool {
	if id, err := p.commit(ctx, commit); err != nil || id != commit {
		return false
	}
	_, err := p.git(ctx, nil, "merge-base", "--is-ancestor", "--end-of-options", commit, tip)
	return err == nil
}

// exports loads what the provider's committed configuration exports. Absent
// consent is a refusal, never a default. An error never quotes the
// configuration: its other settings are not the consumer's to read.
func (p provider) exports(ctx context.Context, commit string) (config.Config, error) {
	raw, err := p.git(ctx, nil, "cat-file", "blob", commit+":"+config.Dir+"/"+config.File)
	if err != nil {
		return config.Config{}, fail.New(fail.Usage, "the provider must be a strata instance", "no committed %s/%s", config.Dir, config.File)
	}
	cfg, err := config.ParseExport(raw)
	if err != nil {
		return config.Config{}, fail.New(fail.Usage, "run `strata doctor` in that repository", "the provider's %s/%s has no valid [export]", config.Dir, config.File)
	}
	if len(cfg.Export.Paths) == 0 {
		return config.Config{}, fail.New(fail.Usage, "only that repository can allow it: [export] paths in its committed .strata/config.toml", "the provider exports nothing")
	}
	return cfg, nil
}

// blob is one exported file at a commit.
type blob struct {
	path, oid string
	body      []byte
}

func paths(files []blob) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.path)
	}
	return out
}

// files reads the regular files of a commit that every one of cfgs exports and
// only (the consumer's globs; empty = all) keeps, sorted by path. Notes marked
// sensitive are left out.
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
	if err := p.read(ctx, files); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(files, sensitive), nil
}

// sensitive reports whether a note's frontmatter has a sensitive key, at any
// depth and in any letter case, with any value but false. Such a note belongs in
// _private, which lint enforces; one that got past lint must not leave either.
// When the frontmatter is missing or cannot be read, the word anywhere in the
// file counts: better to hold a note back than to guess.
func sensitive(f blob) bool {
	var meta map[string]any
	d, err := doc.Parse(f.path, f.body)
	if err != nil || yaml.Unmarshal(d.Frontmatter, &meta) != nil || len(meta) == 0 {
		return bytes.Contains(bytes.ToLower(f.body), []byte("sensitive"))
	}
	return marksSensitive(meta)
}

func marksSensitive(v any) bool {
	switch v := v.(type) {
	case map[string]any:
		for key, val := range v {
			if (strings.EqualFold(strings.TrimSpace(key), "sensitive") && val != false) || marksSensitive(val) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(v, marksSensitive)
	}
	return false
}

// exported reports whether the provider hands out a path: markdown inside its
// knowledge directory that an export glob matches. A directory whose name
// starts with "_" (_private, _inbox, _questions, _hubs, _archive) never
// leaves, whatever the globs say; nor does .strata, which the copy has of its own.
func exported(cfg config.Config, name string) bool {
	if !strings.HasPrefix(name, path.Clean(cfg.Paths.Knowledge)+"/") || path.Ext(name) != ".md" || path.Clean(name) != name || !filepath.IsLocal(filepath.FromSlash(name)) {
		return false
	}
	if strings.HasPrefix(name, "_") || strings.Contains(name, "/_") {
		return false
	}
	if top, _, _ := strings.Cut(name, "/"); strings.EqualFold(top, config.Dir) {
		return false
	}
	return matches(cfg.Export.Paths, name)
}

func matches(globs []string, name string) bool {
	return slices.ContainsFunc(globs, func(g string) bool { return doublestar.MatchUnvalidated(g, name) })
}

// copyTo makes a module's copy hold exactly files. While the rules that choose
// them stay the same and it only gains notes, the index and vectors are kept.
// Otherwise it starts from nothing, so that no text of a note that was
// withdrawn or cleaned stays in the index; so too when a note the old marker
// lists is gone, which an interrupted delete leaves behind. The marker goes first and comes back
// last: an interrupted sync leaves a copy Open refuses.
func copyTo(inst *config.Instance, c *cache, name string, files []blob, mk marker) (int, error) {
	want := make(map[string][]byte, len(files))
	for _, f := range files {
		want[f.path] = f.body
	}
	same, changed, extra := c.compare(name, want)
	gone := func(note string) bool { return !same[note] }
	markerPath := path.Join(name, config.Dir, markerFile)
	if old, have := readMarker(inst, name); !have || !old.sameRules(mk) || extra || slices.ContainsFunc(old.Files, gone) {
		same = nil
		if err := c.discard(name); err != nil {
			return 0, err
		}
	} else if err := c.root.Remove(markerPath); err != nil {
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
	if err := c.write(path.Join(name, config.Dir, config.File), conf); err != nil {
		return 0, err
	}
	for _, f := range files {
		if same[f.path] {
			continue
		}
		if err := c.write(path.Join(name, f.path), want[f.path]); err != nil {
			return 0, err
		}
	}
	raw, err := json.Marshal(mk)
	if err != nil {
		return 0, fmt.Errorf("encode %s: %w", markerFile, err)
	}
	return changed, c.write(markerPath, raw)
}

// read fills in the contents of files from one git process.
func (p provider) read(ctx context.Context, files []blob) error {
	var in strings.Builder
	for _, f := range files {
		in.WriteString(f.oid + "\n")
	}
	out, err := p.git(ctx, strings.NewReader(in.String()), "cat-file", "--batch")
	if err != nil {
		return err
	}
	r := bufio.NewReader(bytes.NewReader(out))
	for i, f := range files {
		head, err := r.ReadString('\n')
		if err != nil {
			return fmt.Errorf("read %s: %w", f.path, err)
		}
		fields := strings.Fields(head) // "<oid> blob <size>"
		if len(fields) != 3 {
			return fmt.Errorf("read %s: unexpected git answer %q", f.path, strings.TrimSpace(head))
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil {
			return fmt.Errorf("read %s: %w", f.path, err)
		}
		body := make([]byte, size+1) // the content and a newline
		if _, err := io.ReadFull(r, body); err != nil {
			return fmt.Errorf("read %s: %w", f.path, err)
		}
		files[i].body = body[:size]
	}
	return nil
}
