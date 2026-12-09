package index

import (
	"context"
	"fmt"
	"os"

	"github.com/zbmowrey/strata/engine/internal/config"
)

// ShardVector is one live public shard with its stored embedding.
type ShardVector struct {
	ID    string
	Type  string
	Title string
	Path  string
	Vec   []float32
}

// ShardVectors returns the stored embeddings of model for the live public
// shards (the documents duplicate detection compares), sorted by id. It
// embeds nothing: a shard whose vector is missing is simply absent.
func (ix *Index) ShardVectors(ctx context.Context, model string) ([]ShardVector, error) {
	q := "SELECT d.id, coalesce(d.type, ''), d.title, d.path, v.vec FROM vectors v JOIN docs d ON d.rowid = v.doc " +
		"WHERE v.model = ? AND d.kind = 'shard' AND d.private = 0 AND coalesce(d.status, '') IN ('', 'active', 'draft') ORDER BY d.id"
	rows, err := ix.db.QueryContext(ctx, q, model)
	if err != nil {
		return nil, fmt.Errorf("shard vectors: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ShardVector
	for rows.Next() {
		var (
			sv   ShardVector
			blob []byte
		)
		if err := rows.Scan(&sv.ID, &sv.Type, &sv.Title, &sv.Path, &blob); err != nil {
			return nil, fmt.Errorf("shard vectors: %w", err)
		}
		sv.Vec = DecodeVector(nil, blob)
		out = append(out, sv)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("shard vectors: %w", err)
	}
	return out, nil
}

// StoredShardVectors reads ShardVectors from the instance's index as it
// stands, without refreshing or creating it: no index file means no vectors.
func StoredShardVectors(ctx context.Context, inst *config.Instance, model string) ([]ShardVector, error) {
	if _, err := os.Stat(inst.Path(DBFile)); err != nil {
		return nil, nil //nolint:nilerr // no index yet: nothing stored
	}
	ix, _, err := Open(ctx, inst, Options{NoRefresh: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = ix.Close() }()
	return ix.ShardVectors(ctx, model)
}
