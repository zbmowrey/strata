package search

import (
	"context"
	"fmt"
)

// tagDriveMax is the largest tag (in documents) that drives a search plan.
// A driven query probes FTS once per tagged document (≈0.2 ms each at 100k
// documents), while the FTS-first plan costs ≈17 ms whatever the tag size, so
// they break even near 75–100 documents (know R-26 O8). It must not exceed
// fuzzyRowLimit, so a driven fuzzy query sees the same rows as an undriven one.
const tagDriveMax = 100

// fuzzyRowLimit caps the trigram candidates the fuzzy stage reads.
const fuzzyRowLimit = 400

// planDrive keeps w's driving tag only when the tag is small enough to plan
// from (know R-16 O6). Otherwise the search runs the usual FTS-first plan.
func (s *Searcher) planDrive(ctx context.Context, w *where) error {
	if !s.cfg.TagDrive || w.driveTag == "" {
		w.driveTag = ""
		return nil
	}
	var n int
	q := "SELECT count(*) FROM (SELECT DISTINCT doc FROM tags WHERE tag = ? LIMIT ?)"
	if err := s.db().QueryRowContext(ctx, q, w.driveTag, tagDriveMax+1).Scan(&n); err != nil {
		return fmt.Errorf("search plan: %w", err)
	}
	if n > tagDriveMax {
		w.driveTag = ""
	}
	return nil
}

// from returns the FROM clause joining fts to docs, the join predicate to
// AND into WHERE, and the arguments the FROM clause binds (they precede
// every other argument). With a driving tag, SQLite walks the tag's
// documents and probes fts by rowid instead of matching the whole corpus;
// bm25 statistics are corpus-wide either way, so scores are unchanged.
func (w *where) from(fts string) (from, join string, args []any) {
	if w.driveTag == "" {
		return fts + " JOIN docs d ON d.rowid = " + fts + ".rowid", "", nil
	}
	from = "(SELECT DISTINCT doc FROM tags WHERE tag = ?) dt CROSS JOIN " + fts + " CROSS JOIN docs d"
	join = fts + ".rowid = dt.doc AND d.rowid = dt.doc AND "
	return from, join, []any{w.driveTag}
}
