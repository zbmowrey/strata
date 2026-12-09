package srcref

import "testing"

func TestParseFileRef(t *testing.T) {
	t.Parallel()
	root, home := "/inst", "/home/u"
	for _, tc := range []struct {
		ref  string
		want Ref
		ok   bool
	}{
		{"README.md", Ref{Path: "/inst/README.md"}, true},
		{"docs/a.md#usage", Ref{Path: "/inst/docs/a.md"}, true},
		{"engine/x.go:12", Ref{Path: "/inst/engine/x.go"}, true},
		{"engine/x.go:12-40", Ref{Path: "/inst/engine/x.go"}, true},
		{"docs/a.md (Usage; rule 3)", Ref{Path: "/inst/docs/a.md"}, true},
		{"/etc/hosts", Ref{Path: "/etc/hosts"}, true},
		{"~/code/nas/CLAUDE.md (rules 1-4)", Ref{Path: "/home/u/code/nas/CLAUDE.md"}, true},
		{"~/code/k8s origin/main:docs/nas.md", Ref{Repo: "/home/u/code/k8s", Rev: "origin/main", Path: "docs/nas.md"}, true},
		{"~/code/k8s origin/main:docs/nas.md (NFS Exports)", Ref{Repo: "/home/u/code/k8s", Rev: "origin/main", Path: "docs/nas.md"}, true},
		{"~/code/k8s HEAD~2:src/a.go:10-20", Ref{Repo: "/home/u/code/k8s", Rev: "HEAD~2", Path: "src/a.go"}, true},
		// A commit sha is ignored: the working-tree file is read.
		{"~/code/tube@f509f54:docs/spec/a.md", Ref{Path: "/home/u/code/tube/docs/spec/a.md"}, true},
		{"~/code/tube@f509f54:src/a.ts:10-20 (route)", Ref{Path: "/home/u/code/tube/src/a.ts"}, true},
		{"~/code/k8s 2080a8f:docs/cnpg.md", Ref{Path: "/home/u/code/k8s/docs/cnpg.md"}, true},
		{"~/code/k8s 2080a8f0c3d1e9f4b6a7c8d9e0f1a2b3c4d5e6f7:docs/cnpg.md", Ref{Path: "/home/u/code/k8s/docs/cnpg.md"}, true},
		// Skipped: globs, brace lists, placeholders, free text, a rev-less dir+path.
		{"~/code/k8s origin/main:infra/**/values.yaml", Ref{}, false},
		{"~/code/{flix/.env.example,tube/CLAUDE.md}", Ref{}, false},
		{"~/code/<app>/phpstan.neon for each app", Ref{}, false},
		{"~/code/flix/CLAUDE.md (rules) and .env.example", Ref{}, false},
		{"~/code/strata engine/internal/index/refresh.go", Ref{}, false},
		{"~other/x.md", Ref{}, false},
		{"", Ref{}, false},
	} {
		got, ok := Parse(tc.ref, root, home)
		if ok != tc.ok || got != tc.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v, %v", tc.ref, got, ok, tc.want, tc.ok)
		}
	}
}
