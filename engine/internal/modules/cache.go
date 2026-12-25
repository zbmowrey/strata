package modules

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
)

// cache is .strata/cache/modules. Every write and delete of a copy goes through
// it: os.Root refuses a path that leaves the directory, by name or by link.
type cache struct{ root *os.Root }

// openCache opens the module cache, creating it when it is missing.
func openCache(inst *config.Instance) (*cache, error) {
	if err := plainDirs(inst); err != nil {
		return nil, err
	}
	dir := Dir(inst, "")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create the module cache: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open the module cache: %w", err)
	}
	return &cache{root: root}, nil
}

// openCacheFor opens the cache to sync m. A copy that was made from another path,
// or was left half made, is of no use and goes first.
func openCacheFor(inst *config.Instance, m config.Module) (*cache, error) {
	c, err := openCache(inst)
	if err != nil {
		return nil, err
	}
	if mk, have := readMarker(inst, m.Name); !have || mk.Path != m.Path {
		if err := c.discard(m.Name); err != nil {
			c.close()
			return nil, err
		}
	}
	return c, nil
}

func (c *cache) close() { _ = c.root.Close() }

// plainDirs checks that no directory from .strata down to the module cache, and
// on to sub inside it, is a link: what lies behind one is not ours to delete. A
// directory that does not exist yet is fine.
func plainDirs(inst *config.Instance, sub ...string) error {
	dir := inst.Root
	for _, part := range append([]string{config.Dir, "cache", "modules"}, sub...) {
		dir = filepath.Join(dir, part)
		fi, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("check the module cache: %w", err)
		}
		if !fi.IsDir() {
			return fail.New(fail.Usage, "modules are copied and deleted there: put a plain directory in its place", "%s is a link or a file", dir)
		}
	}
	return nil
}

// discard deletes a module's copy with its index. name is one entry of the
// cache; a link is deleted, not what it points to. The marker goes first, so
// that a delete that stops halfway leaves a copy Open refuses; when even that
// fails, copyTo sees that the marker's notes are gone.
func (c *cache) discard(name string) error {
	if name == "." || name == ".." || path.Base(name) != name || filepath.Base(name) != name {
		return fail.New(fail.Runtime, "", "%q is not a directory of the module cache", name)
	}
	_ = c.root.Remove(path.Join(name, config.Dir, markerFile))
	if err := c.root.RemoveAll(name); err != nil {
		return fmt.Errorf("remove the copy of module %s: %w", name, err)
	}
	return nil
}

// write replaces a file of a copy. The old one is removed first: writing into it
// would also change a file outside that shares it by a hard link.
func (c *cache) write(name string, data []byte) error {
	if err := c.root.MkdirAll(path.Dir(name), 0o750); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}
	if err := c.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("replace %s: %w", path.Base(name), err)
	}
	if err := c.root.WriteFile(name, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", path.Base(name), err)
	}
	return nil
}

// compare holds the notes in a module's copy against want (path to content). It
// returns the paths that match, how many differ, are missing or are not wanted,
// and whether the copy has text that want does not: a file that differs or is
// not wanted, one that cannot be read, or a link beside its index.
func (c *cache) compare(name string, want map[string][]byte) (same map[string]bool, changed int, extra bool) {
	same = make(map[string]bool, len(want))
	fsys, stray := c.root.FS(), 0
	err := fs.WalkDir(fsys, name, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir():
			return nil
		case strings.HasPrefix(p, name+"/"+config.Dir+"/"): // the copy's configuration and index
			extra = extra || !d.Type().IsRegular()
			return nil
		}
		rel := p[len(name)+1:]
		body, wanted := want[rel]
		if wanted && d.Type().IsRegular() {
			have, err := c.root.ReadFile(p)
			if err != nil {
				return fmt.Errorf("read the copy: %w", err)
			}
			if bytes.Equal(have, body) {
				same[rel] = true
				return nil
			}
		}
		extra = true
		if !wanted {
			stray++
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		extra = true
	}
	return same, stray + len(want) - len(same), extra
}
