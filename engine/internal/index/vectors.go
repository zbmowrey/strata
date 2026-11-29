package index

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
)

// VectorKindsSQL lists the kinds that get vectors: knowledge shards and inbox
// items, the documents the R-11 dense measurements embedded. Other kinds stay
// lexical-only.
const VectorKindsSQL = "('shard', 'inbox')"

// vectorBatch is the number of documents embedded per write transaction, so
// an interrupted backfill keeps its progress.
const vectorBatch = 32

// VectorStats describes one SyncVectors pass.
type VectorStats struct {
	Elapsed  time.Duration
	Embedded int
	Dropped  int  // vectors of another model removed
	Skipped  bool // another process held the writer lock
}

// VectorCounts reports how many documents eligible for vectors have one
// from model.
func (ix *Index) VectorCounts(ctx context.Context, model string) (have, eligible int, err error) {
	q := "SELECT count(*), count(v.doc) FROM docs d LEFT JOIN vectors v ON v.doc = d.rowid AND v.model = ? WHERE d.kind IN " + VectorKindsSQL
	if err := ix.db.QueryRowContext(ctx, q, model).Scan(&eligible, &have); err != nil {
		return 0, 0, fmt.Errorf("count vectors: %w", err)
	}
	return have, eligible, nil
}

// vecTodo is a document that needs a vector.
type vecTodo struct {
	src, kind string
	rowid     int64
}

// SyncVectors embeds every eligible document without a vector from emb's
// model (new and changed documents get new rows, so this covers both) and
// drops vectors of other models. With nothing to do it costs one query and
// takes no lock; when another process holds the writer lock it skips.
// onStart, if set, is told how many documents are about to be embedded.
func (ix *Index) SyncVectors(ctx context.Context, emb embed.Embedder, onStart func(n int)) (VectorStats, error) {
	start := time.Now()
	model := emb.ModelID()
	have, eligible, err := ix.VectorCounts(ctx, model)
	if err != nil {
		return VectorStats{}, err
	}
	var foreign int
	if err := ix.db.QueryRowContext(ctx, "SELECT count(*) FROM vectors WHERE model != ?", model).Scan(&foreign); err != nil {
		return VectorStats{}, fmt.Errorf("count vectors: %w", err)
	}
	if have == eligible && foreign == 0 {
		return VectorStats{Elapsed: time.Since(start)}, nil
	}
	lock, err := fsutil.TryLock(ix.inst.Path(LockFile))
	if errors.Is(err, fsutil.ErrLocked) {
		return VectorStats{Skipped: true, Elapsed: time.Since(start)}, nil
	}
	if err != nil {
		return VectorStats{}, lockErr(err)
	}
	defer func() { _ = lock.Unlock() }()
	st := VectorStats{}
	res, err := ix.db.ExecContext(ctx, "DELETE FROM vectors WHERE model != ?", model)
	if err != nil {
		return st, fmt.Errorf("drop vectors: %w", err)
	}
	n, _ := res.RowsAffected()
	st.Dropped = int(n)
	todo, err := ix.missingVectors(ctx, model)
	if err != nil {
		return st, err
	}
	if onStart != nil && len(todo) > 0 {
		onStart(len(todo))
	}
	for i := 0; i < len(todo); i += vectorBatch {
		batch := todo[i:min(i+vectorBatch, len(todo))]
		k, err := ix.embedBatch(ctx, emb, batch)
		st.Embedded += k
		if err != nil {
			return st, err
		}
	}
	st.Elapsed = time.Since(start)
	return st, nil
}

func (ix *Index) missingVectors(ctx context.Context, model string) ([]vecTodo, error) {
	rows, err := ix.db.QueryContext(ctx, "SELECT d.rowid, d.src, d.kind FROM docs d LEFT JOIN vectors v ON v.doc = d.rowid AND v.model = ? WHERE d.kind IN "+VectorKindsSQL+" AND v.doc IS NULL ORDER BY d.src", model)
	if err != nil {
		return nil, fmt.Errorf("list missing vectors: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []vecTodo
	for rows.Next() {
		var t vecTodo
		if err := rows.Scan(&t.rowid, &t.src, &t.kind); err != nil {
			return nil, fmt.Errorf("list missing vectors: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list missing vectors: %w", err)
	}
	return out, nil
}

// embedBatch embeds a batch (outside any transaction) and stores it in one.
func (ix *Index) embedBatch(ctx context.Context, emb embed.Embedder, batch []vecTodo) (int, error) {
	vecs := make([][]float32, len(batch))
	for i, t := range batch {
		text, err := ix.vectorText(t)
		if err != nil {
			continue // vanished or unreadable: the next refresh removes or re-adds it
		}
		vecs[i] = emb.Embed(text)
	}
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store vectors: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	st, err := tx.PrepareContext(ctx, "INSERT OR REPLACE INTO vectors(doc, model, dim, vec) SELECT ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM docs WHERE rowid = ?)")
	if err != nil {
		return 0, fmt.Errorf("store vectors: %w", err)
	}
	defer func() { _ = st.Close() }()
	n := 0
	for i, v := range vecs {
		if v == nil {
			continue
		}
		if _, err := st.ExecContext(ctx, batch[i].rowid, emb.ModelID(), len(v), EncodeVector(v), batch[i].rowid); err != nil {
			return 0, fmt.Errorf("store vectors: %w", err)
		}
		n++
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store vectors: %w", err)
	}
	return n, nil
}

// vectorText re-reads a document's source and returns the text to embed:
// title, summary and aliases, then the body (the R-11 recipe; the encoder
// truncates at 512 tokens).
func (ix *Index) vectorText(t vecTodo) (string, error) {
	abs := ix.inst.Path(filepath.FromSlash(t.src))
	raw, err := os.ReadFile(abs) //nolint:gosec // G304: an indexed file inside the instance
	if err != nil {
		return "", fmt.Errorf("read %s: %w", t.src, err)
	}
	recs := ix.x.extract(corpus.File{Rel: t.src, Abs: abs, Kind: corpus.Kind(t.kind)}, raw)
	if len(recs) != 1 {
		return "", fmt.Errorf("%s: %d records", t.src, len(recs))
	}
	return VectorText(&recs[0]), nil
}

// VectorText is the text embedded for a record.
func VectorText(r *Record) string {
	return strings.Join([]string{r.Title, r.Summary, strings.Join(r.Aliases, " ")}, " ") + "\n" + r.Body
}

// EncodeVector serializes a vector as little-endian float32s.
func EncodeVector(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
	}
	return b
}

// DecodeVector parses EncodeVector's output into dst (resized as needed).
func DecodeVector(dst []float32, b []byte) []float32 {
	n := len(b) / 4
	if cap(dst) < n {
		dst = make([]float32, n)
	}
	dst = dst[:n]
	for i := range dst {
		dst[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return dst
}
