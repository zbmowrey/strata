package lint

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/doc"
	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// aliasDoc is one in-memory corpus file for the alias/shared table tests.
type aliasDoc struct {
	rel     string
	kind    corpus.Kind
	aliases string // the aliases: value, YAML flow list
}

func aliasItems(t *testing.T, docs []aliasDoc) []*item {
	t.Helper()
	items := make([]*item, 0, len(docs))
	for _, d := range docs {
		it := &item{file: corpus.File{Rel: d.rel, Kind: d.kind}}
		if d.kind == corpus.Script {
			raw := fmt.Sprintf("summary: x\nstatus: active\naliases: %s\n", d.aliases)
			meta, err := doc.ParseYAML([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			it.meta, it.doc = meta, &doc.Doc{Path: d.rel, Raw: []byte(raw), Meta: meta}
		} else {
			parsed, err := doc.Parse(d.rel, fmt.Appendf(nil, "---\ntitle: x\naliases: %s\n---\nBody.\n", d.aliases))
			if err != nil {
				t.Fatal(err)
			}
			it.doc, it.meta = parsed, parsed.Meta
		}
		it.id = idOf(it)
		items = append(items, it)
	}
	return items
}

func TestSharedAliases(t *testing.T) {
	t.Parallel()
	const (
		a = "knowledge/x/a/alpha.md"
		b = "knowledge/x/b/beta.md"
		c = "knowledge/x/c/gamma.md"
		h = "knowledge/_hubs/hub-x.md"
		s = "scripts/x/deploy/manifest.yaml"
	)
	cases := []struct {
		name string
		docs []aliasDoc
		want []string // "file: message" per finding, in report order
	}{
		{
			name: "no shared alias",
			docs: []aliasDoc{{a, corpus.Shard, "[one]"}, {b, corpus.Shard, "[two]"}},
		},
		{
			name: "one document repeating its own alias is not shared",
			docs: []aliasDoc{{a, corpus.Shard, "[one, One, ' one ']"}, {b, corpus.Shard, "[two]"}},
		},
		{
			name: "two shards: the lower id resolves, both are told",
			docs: []aliasDoc{{b, corpus.Shard, "[deploy]"}, {a, corpus.Shard, "[deploy]"}},
			want: []string{
				b + `: alias "deploy" is also declared by "alpha" (` + a + `); it resolves to "alpha" (best kind, then lowest id)`,
				a + `: alias "deploy" is also declared by "beta" (` + b + `); it resolves to this document (best kind, then lowest id)`,
			},
		},
		{
			name: "case and surrounding whitespace are normalised",
			docs: []aliasDoc{{a, corpus.Shard, "['Release Train ']"}, {b, corpus.Shard, "[release train]"}},
			want: []string{
				a + `: alias "release train" is also declared by "beta" (` + b + `); it resolves to this document (best kind, then lowest id)`,
				b + `: alias "release train" is also declared by "alpha" (` + a + `); it resolves to "alpha" (best kind, then lowest id)`,
			},
		},
		{
			name: "inner whitespace is not normalised",
			docs: []aliasDoc{{a, corpus.Shard, "['release  train']"}, {b, corpus.Shard, "[release train]"}},
		},
		{
			name: "kind rank beats id: a shard owns over a hub and a script",
			docs: []aliasDoc{{h, corpus.Hub, "[ship]"}, {s, corpus.Script, "[ship]"}, {c, corpus.Shard, "[ship]"}},
			want: []string{
				h + `: alias "ship" is also declared by "deploy" (` + s + `), "gamma" (` + c + `); it resolves to "gamma" (best kind, then lowest id)`,
				s + `: alias "ship" is also declared by "hub-x" (` + h + `), "gamma" (` + c + `); it resolves to "gamma" (best kind, then lowest id)`,
				c + `: alias "ship" is also declared by "hub-x" (` + h + `), "deploy" (` + s + `); it resolves to this document (best kind, then lowest id)`,
			},
		},
		{
			name: "a document whose id is the alias wins over every declarer",
			docs: []aliasDoc{{a, corpus.Shard, "[gamma]"}, {b, corpus.Shard, "[gamma]"}, {c, corpus.Shard, "[other]"}},
			want: []string{
				a + `: alias "gamma" is also declared by "beta" (` + b + `); it resolves to "gamma" (its id)`,
				b + `: alias "gamma" is also declared by "alpha" (` + a + `); it resolves to "gamma" (its id)`,
			},
		},
		{
			name: "only the shared alias of several is reported",
			docs: []aliasDoc{{a, corpus.Shard, "[solo, both]"}, {b, corpus.Shard, "[both]"}},
			want: []string{
				a + `: alias "both" is also declared by "beta" (` + b + `); it resolves to this document (best kind, then lowest id)`,
				b + `: alias "both" is also declared by "alpha" (` + a + `); it resolves to "alpha" (best kind, then lowest id)`,
			},
		},
		{
			name: "inbox items and project files are not alias declarers",
			docs: []aliasDoc{{a, corpus.Shard, "[deploy]"}, {"knowledge/_inbox/x.md", corpus.Inbox, "[deploy]"}, {"projects/p/project.md", corpus.Project, "[deploy]"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			items := aliasItems(t, tc.docs)
			tbl := buildTable(items)
			var got []string
			for _, it := range items {
				for _, f := range tbl.sharedAliases(it) {
					if f.Rule != RuleAliasShared || f.Severity != finding.Warning || f.Line != 3 || !strings.Contains(f.FixHint, "one document") {
						t.Fatalf("finding %+v", f)
					}
					got = append(got, f.File+": "+f.Message)
				}
			}
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

// TestSharedAliasRun: the rule runs in a plain lint over the corpus, as a
// warning, and only on the selected files.
func TestSharedAliasRun(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	const pool = "knowledge/database/postgres/postgres-connection-pool.md"
	testutil.WriteFile(t, dir, "knowledge/database/postgres/pg-pool-sizing.md",
		"---\nid: pg-pool-sizing\ntitle: Pool sizing\nsummary: How big the pool is.\ntype: fact\ntags: [postgres]\naliases: [PG-Pool]\n"+
			"status: active\ntrust: verified\ncreated: 2026-06-01\nupdated: 2026-06-01\nsources: []\n---\nSee [[postgres-connection-pool]].\n")
	inst := open(t, dir)
	rep, err := Run(inst, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []finding.Finding
	for _, f := range rep.Findings {
		if f.Rule == RuleAliasShared {
			got = append(got, f)
		}
	}
	if len(got) != 2 || got[0].Severity != finding.Warning || !strings.Contains(got[1].Message, `it resolves to "pg-pool-sizing"`) {
		t.Fatalf("findings: %+v", got)
	}
	rep, err = Run(inst, Options{Paths: []string{pool}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Findings) != 1 || rep.Findings[0].File != pool || rep.Findings[0].Rule != RuleAliasShared {
		t.Fatalf("selected: %+v", rep.Findings)
	}
}
