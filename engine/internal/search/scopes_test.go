package search

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const deployScope = `
[[search.scopes]]
name = "deploy"
paths = ["knowledge/infra/deploy/**"]
terms = ["rollout", "freeze window", "blue-green"]
`

// scopedFixture opens instance-basic with extra config appended.
func scopedFixture(t *testing.T, extra string) *index.Index {
	t.Helper()
	dir := testutil.CopyFixture(t, "instance-basic")
	p := filepath.Join(dir, config.Dir, config.File)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(raw, []byte(extra)...), 0o600); err != nil {
		t.Fatal(err)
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

func withDense(t *testing.T, ix *index.Index) *Searcher {
	t.Helper()
	emb := &testutil.FakeEmbedder{}
	if _, err := ix.SyncVectors(t.Context(), emb, nil); err != nil {
		t.Fatal(err)
	}
	return New(ix).WithEmbedder(emb)
}

func scoped(t *testing.T, s *Searcher, q string, limit int, act Activate) *Result {
	t.Helper()
	parsed, err := Parse(q)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Search(t.Context(), Request{Query: parsed, Raw: q, Limit: limit, Explain: true, Scope: Scope{Today: today}, Activate: act})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func hit(t *testing.T, res *Result, id string) Hit {
	t.Helper()
	i := slices.IndexFunc(res.Hits, func(h Hit) bool { return h.ID == id })
	if i < 0 {
		t.Fatalf("%s not in %v", id, ids(res.Hits))
	}
	return res.Hits[i]
}

func TestScopeMembership(t *testing.T) {
	t.Parallel()
	set := compileScopes(config.Search{ScopeDemote: 0.5, Scopes: []config.SearchScope{{
		Name: "app", Paths: []string{"knowledge/code/app/**", "knowledge/*/app-*.md"}, Topics: []string{"app"},
		Exempt: []string{"knowledge/code/app/overview.md", "knowledge/code/app/hubs/**"},
	}}})
	d := &set.defs[0]
	for _, c := range []struct {
		path, topic string
		want        bool
	}{
		{"knowledge/code/app/a.md", "", true},
		{"knowledge/code/app/deep/b.md", "", true},
		{"knowledge/code/application/a.md", "", false},
		{"knowledge/code/app-notes.md", "", true},
		{"knowledge/other/x.md", "app", true},
		{"knowledge/other/x.md", "other", false},
		{"knowledge/code/app/overview.md", "app", false},
		{"knowledge/code/app/hubs/h.md", "", false},
	} {
		if got := d.member(c.path, c.topic); got != c.want {
			t.Errorf("member(%q, %q) = %v, want %v", c.path, c.topic, got, c.want)
		}
	}
	if d.demote != 0.5 || compileScopes(config.Search{}) != nil {
		t.Errorf("default demote %v, or scopes compiled from nothing", d.demote)
	}
}

func TestScopeActivation(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "src"), 0o750); err != nil {
		t.Fatal(err)
	}
	set := compileScopes(config.Search{ScopeDemote: 0.5, Scopes: []config.SearchScope{
		{Name: "tube", Paths: []string{"knowledge/code/tube/**"}, Topics: []string{"tube"}, Terms: []string{"tube", "yt-dlp", "watch later"}, Repos: []string{repo}},
		{Name: "shelf", Paths: []string{"knowledge/code/shelf/**"}, Terms: []string{"shelf"}},
	}})
	also, err := Parse("the tube archive")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, query string
		act         Activate
		want        []string
	}{
		{"no signal", "legal age verification", Activate{}, nil},
		{"term", "tube download fails", Activate{}, []string{"tube"}},
		{"plural and case", "Tubes and SHELVES", Activate{}, []string{"tube"}},
		{"hyphenated term is a phrase", "why does yt-dlp fail", Activate{}, []string{"tube"}},
		{"phrase across words", "watch later list", Activate{}, []string{"tube"}},
		{"phrase needs adjacency", "watch it later", Activate{}, nil},
		{"whole token only", "youtube tubeless", Activate{}, nil},
		{"prefix and negated terms do not activate", "tub* -shelf archive", Activate{}, nil},
		{"or alternative", "archive OR shelf", Activate{}, []string{"shelf"}},
		{"also wording", "video archive", Activate{Also: []Query{also}}, []string{"tube"}},
		{"cwd in repo", "archive", Activate{CWD: filepath.Join(repo, "src")}, []string{"tube"}},
		{"cwd elsewhere", "archive", Activate{CWD: filepath.Dir(repo)}, nil},
		{"named", "archive", Activate{Names: []string{"shelf", "unknown"}}, []string{"shelf"}},
		{"all", "archive", Activate{Names: []string{ScopeAll}}, []string{"tube", "shelf"}},
		{"none beats terms", "tube shelf", Activate{Names: []string{ScopeNone, "tube"}}, nil},
		{"topic filter", "archive topic:tube", Activate{}, []string{"tube"}},
		{"path filter inside the scope", "archive path:knowledge/code/shelf/**", Activate{}, []string{"shelf"}},
		{"wider path filter", "archive path:knowledge/code/**", Activate{}, nil},
	} {
		q, err := Parse(c.query)
		if err != nil {
			t.Fatal(err)
		}
		if got := set.activate(Request{Query: q, Activate: c.act}).activeNames(); !slices.Equal(got, c.want) {
			t.Errorf("%s: active %v, want %v", c.name, got, c.want)
		}
	}
	var none *scopeSet
	if st := none.activate(Request{}); st != nil || st.activeNames() != nil || st.hints(make([]Hit, 5), 3) != nil {
		t.Error("nil scope set is not inert")
	}
}

func TestScopeMultiple(t *testing.T) {
	t.Parallel()
	set := compileScopes(config.Search{ScopeDemote: 0.5, Scopes: []config.SearchScope{
		{Name: "a", Paths: []string{"k/a/**", "k/shared/**"}, Demote: 0.4},
		{Name: "b", Paths: []string{"k/b/**", "k/shared/**"}, Demote: 0.7},
	}})
	apply := func(names []string, path string, exact bool) Hit {
		h := Hit{Path: path, raw: 0.8, Score: 0.8, Exact: exact, Explain: &Explain{}}
		set.activate(Request{Activate: Activate{Names: names}}).apply(&h, "", false)
		return h
	}
	if h := apply(nil, "k/shared/x.md", false); h.Score != 0.56 || !slices.Equal(h.Scopes, []string{"a", "b"}) || h.Explain.ScopeWhy != "b inactive" {
		t.Errorf("both inactive: want the gentlest demote, got %+v %+v", h, h.Explain)
	}
	if h := apply([]string{"a"}, "k/shared/x.md", false); h.Score != 0.8 || h.Explain.Scope != 1 || h.Explain.ScopeWhy != "a active: --scope a" {
		t.Errorf("one active scope must lift the demotion: %+v %+v", h, h.Explain)
	}
	if h := apply(nil, "k/a/x.md", false); h.Score != 0.32 || h.Explain.Scope != 0.4 {
		t.Errorf("per-scope demote: %+v", h)
	}
	if h := apply(nil, "k/a/x.md", true); h.Score != 0.8 || h.scopeMult != 1 || h.Explain.ScopeWhy != "exact match" {
		t.Errorf("exact match demoted: %+v", h)
	}
	if h := apply(nil, "k/other/x.md", false); h.Score != 0.8 || h.Scopes != nil || h.Explain.Scope != 0 {
		t.Errorf("non-member touched: %+v", h)
	}
}

// With no scope configured, or none that holds a document, results are
// byte-identical (lexical and fused); ranking.golden pins the former.
func TestScopesOffIdentical(t *testing.T) {
	t.Parallel()
	_, plainIx := openFixture(t)
	emptyIx := scopedFixture(t, "\n[[search.scopes]]\nname = \"ghost\"\npaths = [\"knowledge/ghost/**\"]\nterms = [\"deploy\"]\n")
	if New(plainIx).scopes != nil {
		t.Fatal("scopes compiled without configuration")
	}
	for _, dense := range []bool{false, true} {
		a, b := New(plainIx), New(emptyIx)
		if dense {
			a, b = withDense(t, plainIx), withDense(t, emptyIx)
		}
		for _, q := range []string{"deploy", "rollback", "undo previous", "how do we deploy", "kind:script side:read-only", "fixtrue"} {
			ra, rb := scoped(t, a, q, 10, Activate{}), scoped(t, b, q, 10, Activate{CWD: t.TempDir()})
			ra.MS, rb.MS, rb.ActiveScopes = 0, 0, nil
			if ra.Dense != nil {
				ra.Dense.EmbedMS, rb.Dense.EmbedMS = 0, 0
			}
			ja, _ := json.Marshal(ra)
			jb, _ := json.Marshal(rb)
			if !bytes.Equal(ja, jb) {
				t.Errorf("dense=%v %q differs:\n%s\n%s", dense, q, ja, jb)
			}
		}
	}
}

func TestScopeDemotesLexical(t *testing.T) {
	t.Parallel()
	_, plainIx := openFixture(t)
	s := New(scopedFixture(t, deployScope))
	base := scoped(t, New(plainIx), "deploy", 10, Activate{})
	res := scoped(t, s, "deploy", 10, Activate{})
	t.Logf("base %v\nscoped %v", ids(base.Hits), ids(res.Hits))
	if base.Hits[0].ID != "deploy-freeze-window" || res.Hits[0].ID != "migrations-run-before-deploy" {
		t.Fatalf("order: base %v scoped %v", ids(base.Hits), ids(res.Hits))
	}
	h, b := hit(t, res, "deploy-freeze-window"), hit(t, base, "deploy-freeze-window")
	if h.Score != round(b.raw/2, 2) || h.Score >= b.Score {
		t.Errorf("score %v, undemoted %v", h.Score, b.Score)
	}
	if !slices.Equal(h.Scopes, []string{"deploy"}) || h.Explain.Scope != 0.5 || h.Explain.ScopeWhy != "deploy inactive" || res.ActiveScopes != nil {
		t.Errorf("hit %+v explain %+v active %v", h, h.Explain, res.ActiveScopes)
	}
	if o := hit(t, res, "migrations-run-before-deploy"); o.Scopes != nil || o.Explain.Scope != 0 {
		t.Errorf("non-member marked: %+v", o)
	}
	// Each activation restores the unscoped order and scores.
	for _, c := range []struct {
		q   string
		act Activate
	}{{"deploy", Activate{Names: []string{"deploy"}}}, {"deploy", Activate{Names: []string{ScopeAll}}}} {
		on := scoped(t, s, c.q, 10, c.act)
		if !slices.Equal(ids(on.Hits), ids(base.Hits)) || on.Hits[0].Score != base.Hits[0].Score || !slices.Equal(on.ActiveScopes, []string{"deploy"}) {
			t.Errorf("%+v: %v, want %v (active %v)", c.act, ids(on.Hits), ids(base.Hits), on.ActiveScopes)
		}
	}
	if on := scoped(t, s, "deploy rollout", 10, Activate{}); !slices.Equal(on.ActiveScopes, []string{"deploy"}) || hit(t, on, "deploy-flow").Explain.ScopeWhy != `deploy active: term "rollout"` {
		t.Errorf("term activation: %v", on.ActiveScopes)
	}
}

// An exact id or alias match is a pin: its scope does not demote it.
func TestScopeKeepsExactPin(t *testing.T) {
	t.Parallel()
	for _, dense := range []bool{false, true} {
		ix := scopedFixture(t, deployScope)
		s := New(ix)
		if dense {
			s = withDense(t, ix)
		}
		res := scoped(t, s, "rollback", 10, Activate{})
		h := res.Hits[0]
		if h.ID != "rollback-procedure" || !h.Exact || h.Score != 1 || h.Explain.Scope != 1 || h.Explain.ScopeWhy != "exact match" {
			t.Errorf("dense=%v: pin %+v %+v", dense, h, h.Explain)
		}
		res = scoped(t, s, "rollback-procedure", 10, Activate{})
		if res.Hits[0].ID != "rollback-procedure" || !res.Hits[0].Exact {
			t.Errorf("dense=%v: id pin %v", dense, ids(res.Hits))
		}
	}
}

// Under dense fusion the factor scales the fused score, so a demoted hit
// moves down even when it tops both lists.
func TestScopeDemotesFused(t *testing.T) {
	t.Parallel()
	_, plainIx := openFixture(t)
	base := scoped(t, withDense(t, plainIx), "undo previous", 10, Activate{})
	s := withDense(t, scopedFixture(t, deployScope))
	res := scoped(t, s, "undo previous", 10, Activate{})
	t.Logf("base %v\nscoped %v", ids(base.Hits), ids(res.Hits))
	const id = "rollback-procedure"
	bi, ri := slices.Index(ids(base.Hits), id), slices.Index(ids(res.Hits), id)
	if bi < 0 || bi > 2 || ri <= bi {
		t.Fatalf("%s: rank %d unscoped, %d scoped", id, bi+1, ri+1)
	}
	b, h := base.Hits[bi], res.Hits[ri]
	if h.Explain.LexRank != b.Explain.LexRank || h.Explain.DenseRank != b.Explain.DenseRank {
		t.Errorf("list ranks moved (the factor must count once, on the fused score): %+v vs %+v", h.Explain, b.Explain)
	}
	if h.Explain.Fused != round(b.Explain.Fused/2, 4) || h.Explain.Scope != 0.5 {
		t.Errorf("fused %v, undemoted %v, scope %v", h.Explain.Fused, b.Explain.Fused, h.Explain.Scope)
	}
	for i := 1; i < len(res.Hits); i++ {
		if res.Hits[i].Explain.Fused > res.Hits[i-1].Explain.Fused {
			t.Errorf("not in fused order at %d: %v", i, ids(res.Hits))
		}
	}
	on := scoped(t, s, "undo previous", 10, Activate{Names: []string{"deploy"}})
	if !slices.Equal(ids(on.Hits), ids(base.Hits)) || hit(t, on, id).Score != b.Score {
		t.Errorf("active scope: %v, want %v", ids(on.Hits), ids(base.Hits))
	}
}

func TestScopeHints(t *testing.T) {
	t.Parallel()
	s := New(scopedFixture(t, deployScope))
	// "deploy" unscoped is led by deploy shards; at --limit 2 none is listed.
	res := scoped(t, s, "deploy", 2, Activate{})
	if len(res.DemotedScopes) != 1 || res.DemotedScopes[0].Name != "deploy" || res.DemotedScopes[0].Hits < 3 {
		t.Fatalf("hint: %+v (%v)", res.DemotedScopes, ids(res.Hits))
	}
	// Listed scope hits, an active scope, or nothing lost: no hint.
	if r := scoped(t, s, "deploy", 10, Activate{}); r.DemotedScopes != nil {
		t.Errorf("hint with scope hits listed: %+v", r.DemotedScopes)
	}
	if r := scoped(t, s, "deploy", 2, Activate{Names: []string{"deploy"}}); r.DemotedScopes != nil {
		t.Errorf("hint for an active scope: %+v", r.DemotedScopes)
	}
	if r := scoped(t, s, "pg pool", 1, Activate{}); r.DemotedScopes != nil {
		t.Errorf("hint with nothing lost: %+v", r.DemotedScopes)
	}
	merged := Interleave([]*Result{res, {Hits: []Hit{{ID: "x", Scopes: []string{"deploy"}}}}}, []string{"deploy", "x"}, 5)
	if merged.DemotedScopes != nil {
		t.Errorf("interleaved listing shows the scope, hint kept: %+v", merged.DemotedScopes)
	}
	if m := Interleave([]*Result{res, {Hits: []Hit{{ID: "x"}}}}, []string{"deploy", "x"}, 5); len(m.DemotedScopes) != 1 {
		t.Errorf("interleave dropped the hint: %+v", m)
	}
}
