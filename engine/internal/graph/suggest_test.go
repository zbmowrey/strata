package graph

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// suggestCorpus is made up: notes about bikes and bread. Each note's vector
// is an angle, so a pair's cosine is that of the difference. front adds
// frontmatter lines to a note, by id.
func suggestCorpus(t *testing.T, front map[string]string) (*Graph, map[string][]float32) {
	t.Helper()
	dir := t.TempDir()
	testutil.WriteFile(t, dir, ".strata/config.toml", "")
	vecs := map[string][]float32{}
	add := func(id, tags, extra, body string, angle float64) {
		title := strings.ToUpper(id[:1]) + strings.ReplaceAll(id[1:], "-", " ")
		testutil.WriteFile(t, dir, "knowledge/home/notes/"+id+".md", fmt.Sprintf("---\nid: %s\ntitle: %s\nsummary: s\ntype: fact\ntags: [%s]\ntrust: inferred\ncreated: 2026-01-01\nupdated: 2026-01-01\n%s---\n%s\n", id, title, tags, extra+front[id], body))
		if angle >= 0 { // negative: no stored vector
			vecs[id] = []float32{float32((1 + angle) * math.Cos(angle)), float32((1 + angle) * math.Sin(angle))} // not unit length
		}
	}
	add("bike-workshop", "bike", "status: active\naliases: [repair-stand]\n", "Hub note.", 0.9)
	add("chain-care", "bike, drivetrain", "status: active\n", "See [[bike-workshop]].", 0.1)
	add("cassette-wear", "bike, drivetrain", "status: draft\n", "See [[bike-workshop]].", 0.2)
	// Linked through an alias, and by `supersedes` alone: never suggested.
	add("tyre-pressure", "bike", "status: active\n", "See [[repair-stand]].", 0.95)
	add("tyre-inserts", "tubeless", "status: active\nsupersedes: [tyre-pressure]\n", "No links.", 0.96)
	// Siblings: the closest pair of all, skipped.
	add("road-disc-brakes", "brakes", "status: active\n", "No links.", 0.5)
	add("old-gravel-disc-brakes", "brakes", "status: active\n", "No links.", 0.5)
	// Reviewed as distinct, which does not mean that a link is unwanted.
	add("sourdough-starter", "bread", "status: active\ndistinct_from: [rye-starter-feeding]\n", "No links.", 3)
	add("rye-starter-feeding", "bread", "status: active\n", "No links.", 3.1)
	add("oven-steam", "bread", "status: active\ndeparts_from: {sourdough-starter: {reason: contract, what: w}}\n", "No links.", -1)
	add("old-chain-advice", "bike, drivetrain", "status: archived\n", "See [[bike-workshop]].", 0.1)
	testutil.WriteFile(t, dir, "knowledge/_private/my-bike.md", "---\nid: my-bike\ntitle: My bike\nsummary: s\ntype: fact\ntags: [bike, drivetrain]\nstatus: active\ntrust: inferred\ncreated: 2026-01-01\nupdated: 2026-01-01\n---\nSee [[bike-workshop]].\n")
	return openDir(t, dir), vecs
}

func TestSuggest(t *testing.T) {
	t.Parallel()
	g, vecs := suggestCorpus(t, nil)
	all, noVec, err := g.Suggest(context.Background(), vecs, 0)
	if err != nil || noVec != 1 || len(all) != 18 { // linked, sibling, archived and private pairs left out
		t.Fatalf("noVec = %d, %v, %d pairs: %v", noVec, err, len(all), all)
	}
	var out strings.Builder
	for _, s := range all[:4] {
		fmt.Fprintf(&out, "%.6f %s (%s) %s (%s)\n", s.Score, s.A, s.ATitle, s.B, s.BTitle)
	}
	testutil.Golden(t, filepath.Join("testdata", "suggest.golden"), []byte(out.String()))
	// 300 notes make more pairs than best buffers; each row scores above the last.
	cut := best(300, 1, nil, func(i int, row []float64) {
		for j := range row {
			row[j] = float64(i + 1)
		}
	})
	if len(cut) != suggestDepth || cut[0] != (scoredPair{pair{298, 299}, 299}) || cut[suggestDepth-1].score != 200 {
		t.Errorf("cut to %d pairs, first %v", len(cut), cut[0])
	}
}

// TestSuggestDeclined: link_declined on either note, by id or by an alias of
// the other one, hides that pair alone; every other row stays as it was.
func TestSuggestDeclined(t *testing.T) {
	t.Parallel()
	list := func(front map[string]string) []Suggestion {
		t.Helper()
		g, vecs := suggestCorpus(t, front)
		out, _, err := g.Suggest(context.Background(), vecs, 0)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	const a, b, renamed = "rye-starter-feeding", "sourdough-starter", "aliases: [Rye-Feeding]\n"
	all := list(nil)
	isPair := func(s Suggestion) bool { return s.A == a && s.B == b }
	rest := slices.DeleteFunc(slices.Clone(all), isPair)
	if len(rest) != len(all)-1 {
		t.Fatalf("pair not suggested without the key: %v", all)
	}
	for name, tc := range map[string]struct {
		front map[string]string
		want  []Suggestion
	}{
		"on the first":        {map[string]string{a: "link_declined: [" + b + "]\n"}, rest},
		"on the second":       {map[string]string{b: "link_declined: [" + a + "]\n"}, rest},
		"on both":             {map[string]string{a: "link_declined: [" + b + "]\n", b: "link_declined: [" + a + "]\n"}, rest},
		"through an alias":    {map[string]string{a: renamed, b: "link_declined: [rye-feeding]\n"}, rest},
		"among others":        {map[string]string{b: "link_declined: [no-such-note, null, " + a + "]\n"}, rest},
		"key gone, alias not": {map[string]string{a: renamed}, all},
		"unknown and own id":  {map[string]string{a: "link_declined: [no-such-note, " + a + "]\n"}, all},
		"empty":               {map[string]string{a: "link_declined: []\n", b: "link_declined:\n"}, all},
	} {
		if got := list(tc.front); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v\nwant %v", name, got, tc.want)
		}
	}
}
