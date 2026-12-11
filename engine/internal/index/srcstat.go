package index

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/srcref"
)

// The source-stat cache remembers the content hash of files that shards
// cite (docs/spec/03-search.md §6.1), keyed by path with the size and
// mtime it was computed at, so that marking drifted hits costs one stat per
// unchanged file. It is created on first use and outside the schema
// version: like the rest of the index it is disposable.
const sourceStatSQL = `CREATE TABLE IF NOT EXISTS source_stat (path TEXT PRIMARY KEY, size INT, mtime_ns INT, hash TEXT) WITHOUT ROWID`

type sourceStat struct {
	path, hash    string
	size, mtimeNS int64
}

// FileHashes returns the current content hash (srcref.HashFile) of each
// regular file in paths; missing, unreadable and directory paths are left
// out. A file whose size and mtime match the cache is not read again.
func (ix *Index) FileHashes(ctx context.Context, paths []string) map[string]string {
	cached := ix.loadSourceStats(ctx, paths)
	out := make(map[string]string, len(paths))
	var fresh []sourceStat
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		size, mtime := fi.Size(), fi.ModTime().UnixNano()
		if c, ok := cached[p]; ok && c.size == size && c.mtimeNS == mtime {
			out[p] = c.hash
			continue
		}
		h, err := srcref.HashFile(p)
		if err != nil {
			continue
		}
		out[p] = h
		fresh = append(fresh, sourceStat{path: p, hash: h, size: size, mtimeNS: mtime})
	}
	if len(fresh) > 0 {
		ix.saveSourceStats(ctx, fresh)
	}
	return out
}

func (ix *Index) loadSourceStats(ctx context.Context, paths []string) map[string]sourceStat {
	out := map[string]sourceStat{}
	if len(paths) == 0 {
		return out
	}
	list, err := json.Marshal(paths)
	if err != nil {
		return out
	}
	rows, err := ix.db.QueryContext(ctx, "SELECT path, size, mtime_ns, hash FROM source_stat WHERE path IN (SELECT value FROM json_each(?))", string(list))
	if err != nil {
		return out // no table yet
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var s sourceStat
		if rows.Scan(&s.path, &s.size, &s.mtimeNS, &s.hash) == nil {
			out[s.path] = s
		}
	}
	if rows.Err() != nil {
		return map[string]sourceStat{}
	}
	return out
}

// saveSourceStats stores fresh hashes, best effort: when another process
// holds the writer lock the rows are dropped and recomputed next time, so a
// search never waits on a refresh.
func (ix *Index) saveSourceStats(ctx context.Context, stats []sourceStat) {
	lock, err := fsutil.TryLock(ix.inst.Path(LockFile))
	if err != nil {
		return
	}
	defer func() { _ = lock.Unlock() }()
	if err := ix.writeSourceStats(ctx, stats); err != nil {
		ix.Events = append(ix.Events, "source-stat cache: "+err.Error())
	}
}

func (ix *Index) writeSourceStats(ctx context.Context, stats []sourceStat) error {
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, sourceStatSQL); err != nil {
		return fmt.Errorf("create: %w", err)
	}
	for _, s := range stats {
		if _, err := tx.ExecContext(ctx, `INSERT INTO source_stat (path, size, mtime_ns, hash) VALUES (?, ?, ?, ?)
			ON CONFLICT(path) DO UPDATE SET size = excluded.size, mtime_ns = excluded.mtime_ns, hash = excluded.hash`,
			s.path, s.size, s.mtimeNS, s.hash); err != nil {
			return fmt.Errorf("upsert: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
