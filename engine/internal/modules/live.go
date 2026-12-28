package modules

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
)

// OpenIndex uses the provider's own index only for explicitly trusted checkouts.
func (m *Module) OpenIndex(ctx context.Context, opts index.Options) (*index.Index, index.Stats, error) {
	if !m.Live || m.Direct {
		ix, stats, err := index.Open(ctx, m.Inst, opts)
		if err != nil {
			return nil, stats, fmt.Errorf("open module index: %w", err)
		}
		return ix, stats, nil
	}
	notes, err := m.liveNotes()
	if err != nil {
		return nil, index.Stats{}, err
	}
	ix, err := index.OpenLive(ctx, m.Inst, notes)
	return ix, index.Stats{}, err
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
