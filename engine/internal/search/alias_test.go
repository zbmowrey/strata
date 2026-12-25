package search

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func aliasShard(id, aliases string) string {
	return "---\nid: " + id + "\ntitle: Okapi " + id + "\nsummary: Okapi alias probe.\ntype: fact\ntags: [okapi]\naliases: [" + aliases + "]\nstatus: active\ntrust: observed\ncreated: 2026-10-01\nupdated: 2026-10-01\n---\nOkapi body.\n"
}

// TestAliasResolutionIndependentOfHistory: an alias that several documents
// declare resolves by a fixed rule (kind rank, then id), not by which
// document the index saw first, and survives the owner's deletion or edit
// (a replay on the testbed instance). Each step is checked against a cold rebuild.
func TestAliasResolutionIndependentOfHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, ix := openFixture(t)
	s := New(ix)
	k := "knowledge/zoo/okapi/"
	resolve := func(label string) string {
		t.Helper()
		res, err := s.Show(ctx, dir, ShowRequest{IDs: []string{"Shared Name"}, Today: today})
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if len(res.Docs) == 0 {
			return "<missing>"
		}
		return res.Docs[0].ID
	}
	step := func(label, want string) {
		t.Helper()
		if _, err := ix.Refresh(ctx, false); err != nil {
			t.Fatal(err)
		}
		if got := resolve(label); got != want {
			t.Errorf("%s: incremental resolves to %s, want %s", label, got, want)
		}
		if _, err := ix.Rebuild(ctx); err != nil {
			t.Fatal(err)
		}
		if got := resolve(label + " (cold)"); got != want {
			t.Errorf("%s: cold rebuild resolves to %s, want %s", label, got, want)
		}
	}
	// A playbook sorts first by id but ranks below shards by kind.
	testutil.WriteFile(t, dir, ".claude/skills/aardvark-okapi/SKILL.md", "---\nname: aardvark-okapi\ndescription: Okapi playbook.\naliases: [shared name]\n---\n# Okapi\n")
	testutil.WriteFile(t, dir, k+"okapi-b.md", aliasShard("okapi-b", "Shared Name"))
	step("b indexed before a", "okapi-b")
	testutil.WriteFile(t, dir, k+"okapi-a.md", aliasShard("okapi-a", "shared name"))
	step("a added after b", "okapi-a")
	if err := os.Remove(filepath.Join(dir, k, "okapi-a.md")); err != nil {
		t.Fatal(err)
	}
	step("owner a deleted", "okapi-b")
	testutil.WriteFile(t, dir, k+"okapi-a.md", aliasShard("okapi-a", "shared name"))
	step("a restored", "okapi-a")
	testutil.WriteFile(t, dir, k+"okapi-a.md", aliasShard("okapi-a", "something else"))
	step("a no longer declares it", "okapi-b")
	if err := os.Remove(filepath.Join(dir, k, "okapi-b.md")); err != nil {
		t.Fatal(err)
	}
	step("only the playbook declares it", "aardvark-okapi")
}
