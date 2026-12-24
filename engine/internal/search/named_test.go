package search

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestNamesProject(t *testing.T) {
	t.Parallel()
	s := New(appFixture(t))
	for _, tc := range []struct {
		query, slug string
		want        bool
	}{
		{"what did ci-flake decide", "ci-flake", true},
		{"what did CI flake decide", "ci-flake", true},
		{"flake in ci", "ci-flake", false},
		{"ci teardown flake", "ci-flake", false},
		{"teardown -ci-flake", "ci-flake", false},
		{"tube download fails", "tube", false},
		{"tube project next step", "tube", true},
		{"where is project tube", "tube", true},
		{"project notes on tube", "tube", false},
		{"youtube project", "tube", false},
		{"anything", "", false},
		// The slug is also a shard's id: the app, unless "project" is beside it.
		{"yard-game rendering engine sprites", "yard-game", false},
		{"yard-game-ops skill", "yard-game", false},
		{"hockey-pool waiver pickups", "hockey-pool", false},
		{"what hosts repsales.net", "repsales-net", false},
		{"yard-game project next step", "yard-game", true},
		{"project hockey-pool handoff", "hockey-pool", true},
		{"repsales.net project plan", "repsales-net", true},
		{"project notes on yard-game", "yard-game", false},
	} {
		q, err := Parse(tc.query)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.namesProject(t.Context(), queryTokens(q), tc.slug)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("%q names %q = %v, want %v", tc.query, tc.slug, got, tc.want)
		}
	}
}

// appFixture is the basic instance plus three apps that each have a shard and
// a project of the same name.
func appFixture(t *testing.T) *index.Index {
	t.Helper()
	dir := testutil.CopyFixture(t, "instance-basic")
	put := func(rel, text string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, app := range []string{"hockey-pool", "yard-game", "repsales-net"} {
		put("knowledge/infra/apps/"+app+".md", "---\nid: "+app+"\ntitle: The "+app+" app\nsummary: How the "+app+" app renders sprites.\ntype: reference\nstatus: active\ntrust: observed\ncreated: 2026-10-01\nupdated: 2026-10-01\n---\nThe "+app+" rendering engine draws sprites.\n")
		put("projects/"+app+"/project.md", "---\nid: "+app+"\ntitle: Build "+app+"\nstatus: active\ngoal: Ship "+app+".\ncreated: 2026-10-01\nupdated: 2026-10-01\n---\nWork on the "+app+" rendering engine and its sprites.\n")
		put("projects/"+app+"/handoff.md", "---\nupdated: 2026-10-01\n---\n## State\nThe "+app+" rendering engine draws sprites.\n## Next\n1. Tune the "+app+" sprites.\n")
	}
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ix, _, err := index.Open(t.Context(), inst, index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	return ix
}

// An app's name alone lifts none of its project's records over its shard;
// with "project" beside it, it does.
func TestDenseAppNamedProject(t *testing.T) {
	t.Parallel()
	ix := appFixture(t)
	emb := &testutil.FakeEmbedder{}
	if _, err := ix.SyncVectors(t.Context(), emb, nil); err != nil {
		t.Fatal(err)
	}
	s := New(ix).WithEmbedder(emb)
	for _, app := range []string{"hockey-pool", "yard-game", "repsales-net"} {
		for text, want := range map[string]bool{app + " rendering engine sprites": false, app + " project rendering engine sprites": true} {
			q, err := Parse(text)
			if err != nil {
				t.Fatal(err)
			}
			res, err := s.Search(t.Context(), Request{Query: q, Limit: 10, Explain: true, Scope: Scope{Today: today}})
			if err != nil {
				t.Fatal(err)
			}
			if res.Dense == nil {
				t.Fatalf("%q: want a dense search", text)
			}
			if got := slices.ContainsFunc(res.Hits, func(h Hit) bool { return h.Explain.ProjectRank > 0 }); got != want {
				t.Errorf("%q lifts project records = %v, want %v: %v", text, got, want, ids(res.Hits))
			}
			if !want && res.Hits[0].ID != app {
				t.Errorf("%q: first hit %s, want the %s shard", text, res.Hits[0].ID, app)
			}
		}
	}
}

// Project records have no vectors, so shards outrank them in a fused search
// unless the query names the project (know L-187, L-190).
func TestDenseNamedProject(t *testing.T) {
	t.Parallel()
	s := denseFixture(t)
	project := func(h Hit) bool { return h.Kind == "project" }

	plain := query(t, s, "why does teardown hang after raising the timeout", 5)
	if plain.Dense == nil || plain.Dense.Gate != GateRelaxed {
		t.Fatalf("want a relaxed dense search: %+v", plain.Dense)
	}
	if slices.ContainsFunc(plain.Hits[:2], project) {
		t.Fatalf("unnamed project leads the shards: %v", ids(plain.Hits))
	}

	q, err := Parse("in ci-flake why does teardown hang after raising the timeout")
	if err != nil {
		t.Fatal(err)
	}
	named, err := s.Search(t.Context(), Request{Query: q, Limit: 10, Explain: true, Scope: Scope{Today: today}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(named.Hits[:2], project) || !slices.ContainsFunc(named.Hits, func(h Hit) bool { return h.Kind == "shard" }) {
		t.Fatalf("named project records should lead beside shards: %v", ids(named.Hits))
	}
	var ranks []int
	for _, h := range named.Hits {
		if h.Explain.ProjectRank > 0 {
			ranks = append(ranks, h.Explain.ProjectRank)
			if !project(h) || !strings.HasPrefix(h.ID, "ci-flake") {
				t.Errorf("%s is not a ci-flake record", h.ID)
			}
		}
	}
	slices.Sort(ranks)
	if !slices.Equal(ranks, []int{1, 2, 3}) {
		t.Errorf("named project ranks = %v, want 1 to %d", ranks, namedPool)
	}
}
