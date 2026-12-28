package knowledge

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/schema"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestTemplatesGolden: every shard type and playbook has a built-in
// template with its required sections and fill markers; `new shard` and
// `new playbook` write it (status active, trust inferred).
func TestTemplatesGolden(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	for _, name := range TemplateNames() {
		body, ok := BuiltinTemplate(name)
		if !ok {
			t.Fatalf("%s: no built-in template", name)
		}
		if p := CheckTemplate(name, body); len(p) != 0 {
			t.Errorf("%s: built-in template: %v", name, p)
		}
		var rel string
		var err error
		if name == PlaybookTemplate {
			rel, err = s.NewPlaybook("tmpl-playbook")
		} else {
			rel, _, err = s.NewShard(NewShardInput{Path: "tmpl/types/tmpl-" + name, Type: name})
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		testutil.Golden(t, filepath.Join("testdata", "templates", name+".golden"), []byte(read(t, dir, rel)))
	}
	if _, ok := BuiltinTemplate("rumor"); ok {
		t.Fatal("template for an unknown type")
	}
}

func TestTemplateOverrideAndCheck(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	testutil.WriteFile(t, dir, TemplateDir+"/fact.md", "Team fact.\n\n<!-- fill: the claim -->\n")
	testutil.WriteFile(t, dir, TemplateDir+"/gotcha.md", "---\nx: 1\n---\n## Symptom\n")
	testutil.WriteFile(t, dir, TemplateDir+"/rumor.md", "<!-- fill: x -->\n")
	testutil.WriteFile(t, dir, TemplateDir+"/notes.txt", "ignored")
	rel, _, err := s.NewShard(NewShardInput{Path: "tmpl/over/over-fact", Type: "fact", Title: "Over", Summary: "S."})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, rel); !strings.HasSuffix(got, "---\nTeam fact.\n\n<!-- fill: the claim · body budget ≤ 6144 bytes, ≤ 120 lines; run strata check --changed before commit -->\n") {
		t.Fatalf("override not used:\n%s", got)
	}
	probs, err := s.TemplateProblems()
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(probs))
	for k := range probs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	want := []string{TemplateDir + "/fact.md", TemplateDir + "/gotcha.md", TemplateDir + "/rumor.md"}
	if !slices.Equal(keys, want) || len(probs[want[0]]) != 0 {
		t.Fatalf("problems: %v", probs)
	}
	got := strings.Join(probs[want[1]], "; ")
	for _, w := range []string{"frontmatter", "## Cause", "## Fix", "no <!-- fill:"} {
		if !strings.Contains(got, w) {
			t.Errorf("gotcha override: %q lacks %q", got, w)
		}
	}
	if !strings.Contains(strings.Join(probs[want[2]], ""), "no such type") {
		t.Errorf("unknown type: %v", probs[want[2]])
	}
	if p := CheckTemplate("fact", " \n"); len(p) != 1 || p[0] != "is empty" {
		t.Errorf("empty: %v", p)
	}
	// No override directory: no problems.
	if p, err := newStoreOnly(t).TemplateProblems(); err != nil || len(p) != 0 {
		t.Fatalf("no dir: %v %v", p, err)
	}
}

func newStoreOnly(t *testing.T) *Store {
	t.Helper()
	s, _ := newStore(t)
	return s
}

func TestPrefill(t *testing.T) {
	t.Parallel()
	cases := []struct{ body, text, want string }{
		{"<!-- fill: claim -->\n\n## Fix\n<!-- fill: x -->\n", "The claim.", "The claim.\n\n## Fix\n<!-- fill: x -->\n"},
		{"\n<!-- fill: a\nstill a -->\n\nrest\n", "T", "\nT\n\nrest\n"},
		{"## Rule\n<!-- fill: r -->\n", "T", "T\n\n## Rule\n<!-- fill: r -->\n"},
		{"Plain intro.\n", "T", "T\n\nPlain intro.\n"},
		{"<!-- fill: claim -->\n", "  ", "<!-- fill: claim -->\n"},
		{"", "T", "T\n\n"},
	}
	for _, c := range cases {
		if got := prefill(c.body, c.text); got != c.want {
			t.Errorf("prefill(%q, %q) = %q, want %q", c.body, c.text, got, c.want)
		}
	}
}

// TestNewShardSimilarity: a likely duplicate blocks the create until it is
// reviewed (--distinct-from, recorded) or forced (docs/spec/14 §4).
func TestNewShardSimilarity(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	dup := NewShardInput{Path: "database/postgres/pool-of-twenty", Type: "fact", Title: "The app uses a pool of 20 connection", Summary: "Dup."}
	_, cands, err := s.NewShard(dup)
	var de *DuplicateError
	if fail.CodeOf(err) != fail.Blocking || !errors.As(err, &de) || len(cands) != 1 || cands[0].ID != "postgres-connection-pool" {
		t.Fatalf("title duplicate: %v %+v", err, cands)
	}
	if got := cands[0].Describe(); got != "postgres-connection-pool  knowledge/database/postgres/postgres-connection-pool.md  title Dice 0.99" {
		t.Errorf("describe: %q", got)
	}
	if err.Error() != "likely duplicate of postgres-connection-pool" {
		t.Errorf("message: %q", err)
	}
	// An alias is reserved even when similarity checks are overridden.
	if _, c, err := s.NewShard(NewShardInput{Path: "database/postgres/pg-pool", Type: "fact", Force: true}); fail.CodeOf(err) != fail.Usage || len(c) != 0 {
		t.Fatalf("alias collision: %v %+v", err, c)
	}
	// A body duplicate (the prefill text of `strata file --new`).
	body := NewShardInput{Path: "x/y/other-words", Type: "fact", Title: "Other words", Body: "Every app instance opens a psycopg_pool.ConnectionPool with max_size=20 and a non-daemon maintenance thread."}
	if _, c, err := s.NewShard(body); fail.CodeOf(err) != fail.Blocking || len(c) != 1 || c[0].BodyJaccard < 0.6 {
		t.Fatalf("body duplicate: %v %+v", err, c)
	}
	if _, _, err := s.NewShard(NewShardInput{Path: dup.Path, Type: "fact", DistinctFrom: []string{"no-such-shard"}}); fail.CodeOf(err) != fail.Usage {
		t.Fatalf("unknown distinct-from: %v", err)
	}
	dup.DistinctFrom = []string{"postgres-connection-pool"}
	rel, cands, err := s.NewShard(dup)
	if err != nil || len(cands) != 0 {
		t.Fatalf("distinct-from: %v %+v", err, cands)
	}
	if got := read(t, dir, rel); !strings.Contains(got, "\n"+schema.KeyDistinctFrom+": [postgres-connection-pool]\n---\n") {
		t.Fatalf("distinct_from not recorded:\n%s", got)
	}
	body.Force = true
	if _, c, err := s.NewShard(body); err != nil || len(c) != 1 {
		t.Fatalf("force: %v %+v", err, c)
	}
	lintClean(t, dir)
}

// TestPlaceholdersStateConfiguredLimits: the title and summary placeholders
// and the body's first fill marker carry the instance's size limits, read
// from config rather than fixed; a body with no marker is left as it is.
func TestPlaceholdersStateConfiguredLimits(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	k := &s.inst.Config.Knowledge
	k.MaxTitle, k.MaxSummary, k.MaxBodyBytes, k.MaxBodyLines = 70, 140, 4000, 90
	rel, _, err := s.NewShard(NewShardInput{Path: "tmpl/limits/limit-fact", Type: "fact"})
	if err != nil {
		t.Fatal(err)
	}
	got := read(t, dir, rel)
	for _, w := range []string{"title, ≤ 70 chars", "search results, ≤ 140 chars", "body budget ≤ 4000 bytes, ≤ 90 lines; run strata check --changed"} {
		if !strings.Contains(got, w) {
			t.Errorf("new shard lacks %q:\n%s", w, got)
		}
	}
	if strings.Count(got, "body budget") != 1 {
		t.Errorf("body budget should appear once:\n%s", got)
	}
	for _, body := range []string{"Plain text.\n", "<!-- fill: unterminated\n"} {
		if out := bodyBudget(body, *k); out != body {
			t.Errorf("bodyBudget(%q) = %q, want unchanged", body, out)
		}
	}
}
