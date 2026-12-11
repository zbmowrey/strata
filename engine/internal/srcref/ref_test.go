package srcref

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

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

// TestParsePathAtSha: "<path>@<sha>" reads the working-tree file when the
// path lies inside a git work tree; anything else keeps the plain-path
// reading (the "@…" stays part of the path).
func TestParsePathAtSha(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := filepath.Join(home, "code", "tube")
	testutil.WriteFile(t, repo, ".git/HEAD", "ref: refs/heads/main\n")
	testutil.WriteFile(t, repo, "docs/a.md", "a\n")
	testutil.WriteFile(t, repo, "docs/b.md@f509f54", "a file whose name ends like a sha\n")
	testutil.WriteFile(t, repo, "pkgs/tool@1.2/x.md", "x\n")
	linked := filepath.Join(home, "code", "linked") // a linked work tree: .git is a file
	testutil.WriteFile(t, linked, ".git", "gitdir: /elsewhere\n")
	plain := filepath.Join(home, "plain")
	testutil.WriteFile(t, plain, "docs/a.md", "a\n")
	root := filepath.Join(home, "inst") // not a git work tree
	sha40 := "2080a8f0c3d1e9f4b6a7c8d9e0f1a2b3c4d5e6f7"
	for _, tc := range []struct {
		ref  string
		want Ref
	}{
		{"~/code/tube/docs/a.md@f509f54", Ref{Path: repo + "/docs/a.md"}},
		{"~/code/tube/docs/a.md@" + sha40 + " (route table)", Ref{Path: repo + "/docs/a.md"}},
		{"~/code/tube/docs/a.md@f509f54#usage", Ref{Path: repo + "/docs/a.md"}},
		{repo + "/docs/a.md" + "@f509f54", Ref{Path: repo + "/docs/a.md"}},
		// A file that left the work tree is still read there (and reported missing).
		{"~/code/tube/docs/gone.md@f509f54", Ref{Path: repo + "/docs/gone.md"}},
		{"~/code/linked/src/a.rs@f509f54", Ref{Path: linked + "/src/a.rs"}},
		// The repository itself, pinned: its directory.
		{"~/code/tube@f509f54", Ref{Path: repo}},
		// Unchanged: a file literally named so wins.
		{"~/code/tube/docs/b.md@f509f54", Ref{Path: repo + "/docs/b.md@f509f54"}},
		// Unchanged: a path that merely contains "@".
		{"~/code/tube/pkgs/tool@1.2/x.md", Ref{Path: repo + "/pkgs/tool@1.2/x.md"}},
		// Unchanged: the suffix is not a sha (not hex, too short, upper case, too long).
		{"~/code/tube/docs/a.md@main", Ref{Path: repo + "/docs/a.md@main"}},
		{"~/code/tube/docs/a.md@f509f5", Ref{Path: repo + "/docs/a.md@f509f5"}},
		{"~/code/tube/docs/a.md@F509F54", Ref{Path: repo + "/docs/a.md@F509F54"}},
		{"~/code/tube/docs/a.md@" + sha40 + "0", Ref{Path: repo + "/docs/a.md@" + sha40 + "0"}},
		// Unchanged: not inside a git work tree.
		{"~/plain/docs/a.md@f509f54", Ref{Path: plain + "/docs/a.md@f509f54"}},
		{"notes/a.md@f509f54", Ref{Path: root + "/notes/a.md@f509f54"}},
	} {
		if got, ok := Parse(tc.ref, root, home); !ok || got != tc.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", tc.ref, got, ok, tc.want)
		}
	}
}

// TestParseVersionedPackage: "<name>@<semver>:<path>" is a file in a
// published package version unless a directory of that name exists.
func TestParseVersionedPackage(t *testing.T) {
	t.Parallel()
	root, home := t.TempDir(), "/home/u"
	testutil.WriteFile(t, root, "vendored@1.2.3/src/a.rs", "a\n")
	for _, tc := range []struct {
		ref  string
		want Ref
		ok   bool
	}{
		{"laravel-rust@0.1.4:src/foo.rs", Ref{Pkg: "laravel-rust@0.1.4", Path: "src/foo.rs"}, true},
		{"laravel-rust@0.1.4:src/foo.rs:10-20 (queue args)", Ref{Pkg: "laravel-rust@0.1.4", Path: "src/foo.rs"}, true},
		{"laravel-rust@0.1.4:./docs/a.md#usage", Ref{Pkg: "laravel-rust@0.1.4", Path: "docs/a.md"}, true},
		{"serde_json@1.0.0-rc.1+build.5:src/lib.rs", Ref{Pkg: "serde_json@1.0.0-rc.1+build.5", Path: "src/lib.rs"}, true},
		// Unchanged: an existing directory named like a package version.
		{"vendored@1.2.3:src/a.rs", Ref{Path: root + "/vendored@1.2.3:src/a.rs"}, true},
		// Unchanged: a path separator before the "@", no path, not a semver.
		{"crates/foo@0.1.4:src/a.rs", Ref{Path: root + "/crates/foo@0.1.4:src/a.rs"}, true},
		{"~/code/foo@0.1.4:src/a.rs", Ref{Path: "/home/u/code/foo@0.1.4:src/a.rs"}, true},
		{"foo@0.1.4", Ref{Path: filepath.Join(root, "foo@0.1.4")}, true},
		{"foo@0.1:src/a.rs", Ref{Path: root + "/foo@0.1:src/a.rs"}, true},
		{"foo@v0.1.4:src/a.rs", Ref{Path: root + "/foo@v0.1.4:src/a.rs"}, true},
		{"foo@latest:src/a.rs", Ref{Path: root + "/foo@latest:src/a.rs"}, true},
		{"foo@0.1.4:src/*.rs", Ref{}, false},
	} {
		got, ok := Parse(tc.ref, root, home)
		if ok != tc.ok || got != tc.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v, %v", tc.ref, got, ok, tc.want, tc.ok)
		}
		if got.Versioned() != (tc.want.Pkg != "") {
			t.Errorf("Parse(%q).Versioned() = %v", tc.ref, got.Versioned())
		}
	}
	// Nothing is read for a versioned ref.
	p := NewProber()
	v := Ref{Pkg: "laravel-rust@0.1.4", Path: "src/foo.rs"}
	if c := p.Content(context.Background(), v); !c.Unresolved || c.Missing {
		t.Errorf("Content(versioned) = %+v", c)
	}
	if c := p.LastChange(context.Background(), v); !c.Unresolved || c.Via != "" {
		t.Errorf("LastChange(versioned) = %+v", c)
	}
}
