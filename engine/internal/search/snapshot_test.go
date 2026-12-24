package search

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/index"
)

// TestRefreshBetweenReads commits a refresh that re-indexes one shard before
// each read of a request in turn. Re-indexing gives the shard a new rowid, so
// a request that does not read one snapshot loses it at some point (know R-16
// S-1). Unlike TestSearchDuringEdits it does not depend on timing.
func TestRefreshBetweenReads(t *testing.T) {
	t.Parallel()
	const id, other = "pytest-fixture-teardown", "pgbouncer-transaction-mode"
	requests := map[string]func(s *Searcher, root string) ([]string, error){
		"search": func(s *Searcher, _ string) ([]string, error) {
			q, err := Parse("fixture teardown")
			if err != nil {
				return nil, err
			}
			res, err := s.Search(context.Background(), Request{Query: q, Raw: "fixture teardown", Limit: 5, Scope: Scope{Today: today}})
			if err != nil {
				return nil, err
			}
			return ids(res.Hits), nil
		},
		"show": func(s *Searcher, root string) ([]string, error) {
			res, err := s.Show(context.Background(), root, ShowRequest{IDs: []string{id}, Today: today})
			if err != nil {
				return nil, err
			}
			var out []string
			for _, d := range res.Docs {
				out = append(out, d.ID)
			}
			return out, nil
		},
		"related": func(s *Searcher, _ string) ([]string, error) {
			hits, err := s.Related(context.Background(), "pytest fixtures leak database connections unless torn down", 3, today)
			return ids(hits), err
		},
	}
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, ix := openFixture(t)
			// The refresh runs on its own index handle, as another process would.
			writer, _, err := index.Open(context.Background(), ix.Instance(), index.Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = writer.Close() })

			reads := 0
			counting := New(ix)
			counting.beforeRead = func() { reads++ }
			if got, err := request(counting, dir); err != nil || !slices.Contains(got, id) {
				t.Fatalf("without a refresh: %v %v", got, err)
			}
			if reads < 2 {
				t.Fatalf("%d reads: no gap to test", reads)
			}
			for gap := 1; gap <= reads; gap++ {
				// SQLite hands the highest rowid out again, so the shard indexed
				// last would keep its rowid: make that another one.
				reindex(t, writer, dir, other, gap)
				s, n := New(ix), 0
				s.beforeRead = func() {
					n++
					if n == gap {
						reindex(t, writer, dir, id, gap)
					}
				}
				got, err := request(s, dir)
				if err != nil || !slices.Contains(got, id) {
					t.Errorf("refresh before read %d of %d: %s lost: %v %v", gap, reads, id, got, err)
				}
				if n < gap {
					t.Errorf("the request made %d reads, so no refresh ran before read %d", n, gap)
				}
			}
		})
	}
}

// reindex edits shard id and commits a refresh, and checks that the shard
// got a new rowid: otherwise the refresh could not hide it from anyone.
func reindex(t *testing.T, ix *index.Index, dir, id string, n int) {
	t.Helper()
	ctx := context.Background()
	row := func() (rowid int64, path string) {
		if err := ix.DB().QueryRowContext(ctx, "SELECT rowid, path FROM docs WHERE id = ?", id).Scan(&rowid, &path); err != nil {
			t.Errorf("find %s: %v", id, err)
		}
		return rowid, path
	}
	before, rel := row()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("read shard: %v", err)
		return
	}
	if err := os.WriteFile(path, fmt.Appendf(raw, "\nzqedit%03dx\n", n), 0o600); err != nil {
		t.Errorf("edit shard: %v", err)
		return
	}
	if st, err := ix.Refresh(ctx, true); err != nil || st.Changed != 1 {
		t.Errorf("refresh: %+v %v", st, err)
	}
	if after, _ := row(); after == before {
		t.Errorf("%s kept rowid %d, so this refresh proves nothing", id, after)
	}
}
