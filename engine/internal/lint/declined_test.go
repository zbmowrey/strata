package lint

import (
	"slices"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestLinkDeclinedRefs: unknown ids and the shard's own are reported; a
// renamed shard's old id is not, since `related --suggest` follows it.
func TestLinkDeclinedRefs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	testutil.WriteFile(t, dir, ".strata/config.toml", "")
	shard := func(id, extra string) {
		testutil.WriteFile(t, dir, "knowledge/home/bread/"+id+".md", "---\nid: "+id+"\ntitle: "+id+"\nsummary: s\ntype: fact\ntags: [bread]\n"+
			"status: active\ntrust: inferred\ncreated: 2026-01-01\nupdated: 2026-01-01\n"+extra+"---\nText.\n")
	}
	shard("rye-starter", "aliases: [rye-feeding]\n")
	shard("oven-steam", "aliases: [steam]\nlink_declined: [rye-starter, rye-feeding, no-such-shard, oven-steam, steam]\n")
	rep, err := Run(open(t, dir), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range rep.Findings {
		if f.Rule == RuleRef && f.Severity == finding.Warning {
			got = append(got, f.Message)
		}
		if f.Rule == "schema/unknown-key" {
			t.Errorf("link_declined is not a known key: %+v", f)
		}
	}
	slices.Sort(got)
	want := []string{`link_declined: "no-such-shard" does not resolve`, `link_declined: "oven-steam" is this shard itself`, `link_declined: "steam" is this shard itself`}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
