package search

import (
	"slices"
	"testing"
)

// TestTagDriveIdentical checks that driving the plan from a small tag
// returns exactly the undriven hits, scores and totals (know R-16 O6).
func TestTagDriveIdentical(t *testing.T) {
	t.Parallel()
	_, ix := openFixture(t)
	plain := New(ix)
	driven := New(ix)
	driven.cfg.TagDrive = true
	for _, q := range []string{
		"tag:database migration", "tag:migrations rollback alembic", "tag:alembic autogenerat",
		"tag:database -tag:review migration", "tag:nosuchtag migration", "tag:database",
	} {
		a, b := query(t, plain, q, 10), query(t, driven, q, 10)
		if !slices.Equal(ids(a.Hits), ids(b.Hits)) || a.Total != b.Total {
			t.Fatalf("%q: driven %v (total %d) != plain %v (total %d)", q, ids(b.Hits), b.Total, ids(a.Hits), a.Total)
		}
		for i := range a.Hits {
			if a.Hits[i].Score != b.Hits[i].Score {
				t.Fatalf("%q: score of %s differs: %v vs %v", q, a.Hits[i].ID, a.Hits[i].Score, b.Hits[i].Score)
			}
		}
	}
}

func TestWhereFrom(t *testing.T) {
	t.Parallel()
	w := &where{}
	if from, join, args := w.from("docs_fts"); join != "" || args != nil || from != "docs_fts JOIN docs d ON d.rowid = docs_fts.rowid" {
		t.Fatalf("undriven: %q %q %v", from, join, args)
	}
	w.driveTag = "db"
	from, join, args := w.from("names_tri")
	if from != "(SELECT DISTINCT doc FROM tags WHERE tag = ?) dt CROSS JOIN names_tri CROSS JOIN docs d" ||
		join != "names_tri.rowid = dt.doc AND d.rowid = dt.doc AND " || len(args) != 1 || args[0] != "db" {
		t.Fatalf("driven: %q %q %v", from, join, args)
	}
}

func TestDriveTagFirstPositive(t *testing.T) {
	t.Parallel()
	q, err := Parse("-tag:old tag:Billing tag:infra x")
	if err != nil {
		t.Fatal(err)
	}
	w, err := buildWhere(q.Filters, Scope{})
	if err != nil {
		t.Fatal(err)
	}
	if w.driveTag != "billing" {
		t.Fatalf("driveTag = %q, want billing", w.driveTag)
	}
}

func TestTagDriveCapWithinFuzzyLimit(t *testing.T) {
	t.Parallel()
	if tagDriveMax > fuzzyRowLimit {
		t.Fatalf("tagDriveMax %d > fuzzyRowLimit %d: driven fuzzy results could differ", tagDriveMax, fuzzyRowLimit)
	}
}
