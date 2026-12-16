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
// The table is source_stat2 since v0.1.42 added full (the raw-bytes hash);
// a source_stat table an older binary left is ignored.
const sourceStatSQL = `CREATE TABLE IF NOT EXISTS source_stat2 (path TEXT PRIMARY KEY, size INT, mtime_ns INT, hash TEXT, full TEXT) WITHOUT ROWID`

type sourceStat struct {
	path, hash, full string
	size, mtimeNS    int64
}

// FileHashes returns the current content of each regular file in paths as
// srcref.Content (Hash: the source hash, srcref.HashFile; Full: the
// raw-bytes hash); missing, unreadable and directory paths are left out. A
// file whose size and mtime match the cache is not read again.
func (ix *Index) FileHashes(ctx context.Context, paths []string) map[string]srcref.Content {
	cached := ix.loadSourceStats(ctx, paths)
	out := make(map[string]srcref.Content, len(paths))
	var fresh []sourceStat
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		size, mtime := fi.Size(), fi.ModTime().UnixNano()
		if c, ok := cached[p]; ok && c.size == size && c.mtimeNS == mtime {
			out[p] = srcref.Content{Hash: c.hash, Full: c.full}
			continue
		}
		h, full, err := srcref.HashFileBoth(p)
		if err != nil {
			continue
		}
		out[p] = srcref.Content{Hash: h, Full: full}
		fresh = append(fresh, sourceStat{path: p, hash: h, full: full, size: size, mtimeNS: mtime})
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
	rows, err := ix.db.QueryContext(ctx, "SELECT path, size, mtime_ns, hash, full FROM source_stat2 WHERE path IN (SELECT value FROM json_each(?))", string(list))
	if err != nil {
		return out // no table yet
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var s sourceStat
		if rows.Scan(&s.path, &s.size, &s.mtimeNS, &s.hash, &s.full) == nil {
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
		if _, err := tx.ExecContext(ctx, `INSERT INTO source_stat2 (path, size, mtime_ns, hash, full) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(path) DO UPDATE SET size = excluded.size, mtime_ns = excluded.mtime_ns, hash = excluded.hash, full = excluded.full`,
			s.path, s.size, s.mtimeNS, s.hash, s.full); err != nil {
			return fmt.Errorf("upsert: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
