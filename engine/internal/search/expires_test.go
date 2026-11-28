package search

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestExpired(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 11, 7, 23, 0, 0, 0, time.UTC)
	for in, want := range map[string]bool{"2026-11-06": true, "2026-11-07": false, "2026-12-01": false, "": false, "soon": false} {
		if got := Expired(in, day); got != want {
			t.Errorf("Expired(%q) = %v, want %v", in, got, want)
		}
	}
}

// An expired shard ranks like a deprecated one and carries the marker, in
// the indexed path, the fallback scan and show.
func TestExpiredShardsDeRanked(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	mk := func(id, extra string) string {
		return fmt.Sprintf("---\nid: %s\ntitle: Zorblax quota snapshot\nsummary: The zorblax quota is 40 units.\ntype: fact\ntags: [quota]\nstatus: active\ntrust: inferred\ncreated: 2026-01-01\nupdated: 2026-01-01\n%s---\nThe zorblax quota is 40 units.\n", id, extra)
	}
	testutil.WriteFile(t, dir, "knowledge/infra/quota/zorblax-quota-old.md", mk("zorblax-quota-old", "expires: 2026-06-30\n"))
	testutil.WriteFile(t, dir, "knowledge/infra/quota/zorblax-quota-new.md", mk("zorblax-quota-new", "expires: 2027-06-30\n"))
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ix, _, err := index.Open(context.Background(), inst, index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	check := func(name string, res *Result) {
		t.Helper()
		if len(res.Hits) < 2 || res.Hits[0].ID != "zorblax-quota-new" || res.Hits[1].ID != "zorblax-quota-old" {
			t.Fatalf("%s: order %v", name, ids(res.Hits))
		}
		old, cur := res.Hits[1], res.Hits[0]
		if !old.Expired || old.Expires != "2026-06-30" || cur.Expired || cur.Expires != "2027-06-30" {
			t.Fatalf("%s: markers %+v %+v", name, old, cur)
		}
		if old.Explain == nil || old.Explain.Status != statusMult["deprecated"] {
			t.Fatalf("%s: expired status multiplier %+v", name, old.Explain)
		}
	}
	parsed, err := Parse("zorblax quota")
	if err != nil {
		t.Fatal(err)
	}
	req := Request{Query: parsed, Raw: "zorblax quota", Limit: 5, Explain: true, Scope: Scope{Today: today}}
	res, err := New(ix).Search(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	check("indexed", res)
	fb, err := Fallback(context.Background(), inst, req)
	if err != nil {
		t.Fatal(err)
	}
	check("fallback", fb)
	shown, err := New(ix).Show(context.Background(), dir, ShowRequest{IDs: []string{"zorblax-quota-old", "zorblax-quota-new"}, Today: today})
	if err != nil || len(shown.Docs) != 2 {
		t.Fatalf("show: %+v %v", shown, err)
	}
	if !shown.Docs[0].Expired || shown.Docs[0].Expires != "2026-06-30" || shown.Docs[1].Expired {
		t.Fatalf("show markers: %+v / %+v", shown.Docs[0], shown.Docs[1])
	}
}
