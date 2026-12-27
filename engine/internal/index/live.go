package index

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/corpus"
)

// OpenLive searches only the approved bytes of the current working tree.
// Nothing persists and even suggestions and link traversal see only these notes.
func OpenLive(ctx context.Context, inst *config.Instance, notes map[string][]byte) (*Index, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, fmt.Errorf("open live search: %w", err)
	}
	db.SetMaxOpenConns(1)
	ix := &Index{db: db, inst: inst, live: notes}
	if err := ix.fillLive(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("index live notes: %w", err)
	}
	return ix, nil
}

func (ix *Index) fillLive(ctx context.Context) error {
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range schemaSQL {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("create schema: %w", err)
		}
	}
	w, err := newWriter(ctx, tx)
	if err != nil {
		return err
	}
	defer w.close()
	x := extractor{layout: corpus.LayoutOf(ix.inst.Config.Paths), cfg: ix.inst.Config}
	for _, name := range slices.Sorted(maps.Keys(ix.live)) {
		f := corpus.File{Rel: name, Kind: corpus.Shard}
		for _, r := range x.extract(f, ix.live[name]) {
			r.Src = name
			if err := w.insert(ctx, &r); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// LiveNotes returns the exact approved input for show, nil for disk indexes.
func (ix *Index) LiveNotes() map[string][]byte { return ix.live }
