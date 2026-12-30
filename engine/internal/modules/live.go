package modules

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
)

// Separate trusted checkouts from snapshots, even at the same path.
// A sync changing the pin or exports must invalidate even --no-refresh reads.
func (m *Module) indexDir(base string) (string, error) {
	if !filepath.IsAbs(base) || strings.ContainsAny(base, "?#%") {
		return "", errors.New("STRATA_MODULE_INDEX_DIR must be an absolute path without SQLite URI escapes or delimiters")
	}
	key := fmt.Sprintf("direct-%x", sha256.Sum256([]byte(m.Inst.Root)))
	if !m.Direct {
		raw, err := os.ReadFile(m.Inst.Path(config.Dir, markerFile))
		if err != nil {
			return "", fmt.Errorf("read snapshot identity: %w", err)
		}
		key = fmt.Sprintf("snapshot-%x-%x", sha256.Sum256([]byte(m.Inst.Root)), sha256.Sum256(raw))
	}
	return filepath.Join(base, key), nil
}

// OpenIndex keeps filtered live modules in memory regardless of storage settings.
func (m *Module) OpenIndex(ctx context.Context, opts index.Options) (*index.Index, index.Stats, error) {
	if m.Live && !m.Direct {
		notes, err := m.liveNotes()
		if err != nil {
			return nil, index.Stats{}, err
		}
		ix, err := index.OpenLive(ctx, m.Inst, notes)
		return ix, index.Stats{}, err
	}
	if base := os.Getenv("STRATA_MODULE_INDEX_DIR"); base != "" {
		dir, err := m.indexDir(base)
		if err != nil {
			return nil, index.Stats{}, err
		}
		opts.Dir = dir
	}
	ix, stats, err := index.Open(ctx, m.Inst, opts)
	if err != nil {
		return nil, stats, fmt.Errorf("open module index: %w", err)
	}
	return ix, stats, nil
}

func (m *Module) liveNotes() (map[string][]byte, error) {
	root, err := os.OpenRoot(m.Inst.Root)
	if err != nil {
		return nil, fmt.Errorf("open live provider: %w", err)
	}
	defer func() { _ = root.Close() }()
	cfg := m.Inst.Config
	dir := cfg.Paths.Knowledge
	notes := map[string][]byte{}
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name != "." && (strings.HasPrefix(path.Base(name), "_") || !strings.HasPrefix(dir+"/", name+"/") && !strings.HasPrefix(name, dir+"/")) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !exported(cfg, name) || len(m.only) > 0 && !matches(m.only, name) {
			return nil
		}
		raw, err := root.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read live note: %w", err)
		}
		if !sensitive(blob{path: name, body: raw}) {
			notes[name] = raw
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk live exports: %w", err)
	}
	return notes, nil
}

func liveModule(src *config.Instance, decl config.Module) *Module {
	cfg := config.Default()
	cfg.Paths.Knowledge = src.Config.Paths.Knowledge
	cfg.Export = src.Config.Export
	cfg.Search.Dense = config.DenseOff
	cfg.Search.DriftCheck = false
	return &Module{Name: decl.Name, Live: true, Inst: &config.Instance{Root: src.Root, Config: cfg}, only: decl.Paths}
}
