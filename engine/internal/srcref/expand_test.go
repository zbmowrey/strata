package srcref

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func memberNames(s Set) []string {
	out := make([]string, 0, len(s.Members))
	for _, m := range s.Members {
		out = append(out, m.Name)
	}
	return out
}

func commitAll(t *testing.T, repo, date string) {
	t.Helper()
	gitOn(t, repo, date, "add", "-A")
	gitOn(t, repo, date, "commit", "--quiet", "-m", date)
}

// expandRepo is a home directory with one git repository, app.
func expandRepo(t *testing.T) (home, repo string) {
	t.Helper()
	home = t.TempDir()
	repo = filepath.Join(home, "app")
	for _, f := range []string{"infra/a/values.yaml", "infra/b/values.yaml", "infra/b/deep/values.yaml", "infra/a/[id].yaml", "docs/x.md", "docs/y.md"} {
		testutil.WriteFile(t, repo, f, f+"\n")
	}
	gitOn(t, repo, "2026-10-01", "init", "--quiet", "-b", "main")
	commitAll(t, repo, "2026-10-01")
	return home, repo
}

func TestExpand(t *testing.T) {
	t.Parallel()
	home, repo := expandRepo(t)
	testutil.WriteFile(t, repo, "infra/c/values.yaml", "untracked\n")
	testutil.WriteFile(t, repo, "tmp/one.log", "untracked\n")
	root := t.TempDir()
	testutil.WriteFile(t, root, "notes/a.txt", "a\n")
	testutil.WriteFile(t, root, "notes/b.txt", "b\n")
	for i := range MaxSetFiles + 1 {
		testutil.WriteFile(t, root, fmt.Sprintf("many/%d.txt", i), "x\n")
	}
	for _, tc := range []struct {
		ref  string
		err  error
		want []string
	}{
		{"~/app/infra/*/values.yaml (SOME_KEY)", nil, []string{"~/app/infra/a/values.yaml", "~/app/infra/b/values.yaml"}},
		{"~/app/infra/**/values.yaml", nil, []string{"~/app/infra/a/values.yaml", "~/app/infra/b/deep/values.yaml", "~/app/infra/b/values.yaml"}},
		{"~/app main:infra/*/values.yaml", nil, []string{"~/app main:infra/a/values.yaml", "~/app main:infra/b/values.yaml"}},
		{"~/app main:*/*.md", nil, []string{"~/app main:docs/x.md", "~/app main:docs/y.md"}},
		{"~/app/infra/a/[id]*", nil, []string{"~/app/infra/a/[id].yaml"}},
		{"~/app/docs/{x, y}.md:3-4", nil, []string{"~/app/docs/x.md", "~/app/docs/y.md"}},
		{"~/{app,other} main:docs/x.md", nil, []string{"~/app main:docs/x.md", "~/other main:docs/x.md"}},
		{"~/app/{docs/{x,y},infra/*/values}.{md,yaml}", ErrUnresolvable, nil}, // infra/*/values.md matches nothing
		{"~/app/{docs/{x,y}.md,infra/a/*.yaml}", nil, []string{"~/app/docs/x.md", "~/app/docs/y.md", "~/app/infra/a/[id].yaml", "~/app/infra/a/values.yaml"}},
		{"~/app/docs/{x,x}.md", nil, []string{"~/app/docs/x.md"}},
		{"~/app/docs/{x,y}.md@0123abc", nil, []string{"~/app/docs/x.md", "~/app/docs/y.md"}},
		{"~/app/tmp/*.log", nil, []string{"~/app/tmp/one.log"}}, // untracked only: what is on disk
		{"notes/*.txt", nil, []string{"notes/a.txt", "notes/b.txt"}},
		{"notes/{a,gone}.txt", nil, []string{"notes/a.txt", "notes/gone.txt"}},
		{"notes/**", ErrUnresolvable, nil}, // no bound on the walk outside git
		{"many/*.txt", ErrTooMany, nil},
		{"many/{1,2,3,4,5,6,7,8,9}{1,2,3,4,5,6,7,8,9}.txt", ErrTooMany, nil},
		{"~/app/docs/*.nope", ErrUnresolvable, nil},
		{"~/app nope:docs/*.md", ErrUnresolvable, nil},
		{"~/* main:docs/x.md", ErrUnresolvable, nil},
		{"~/<name>/docs/*.md", ErrUnresolvable, nil},
		{"docs/${NAME}.md", ErrUnresolvable, nil},
		{"docs/{a,b.md", ErrUnresolvable, nil},
		{"docs/{a,b}.md, c.md", ErrUnresolvable, nil},
		{"foo@0.1.4:src/{a,b}.rs", ErrUnresolvable, nil},
		{"notes/a.txt", ErrUnresolvable, nil}, // one file: Parse's
	} {
		set, err := NewProber().Expand(context.Background(), tc.ref, root, home)
		if !errors.Is(err, tc.err) {
			t.Errorf("%s: err = %v, want %v", tc.ref, err, tc.err)
			continue
		}
		if err == nil && !slices.Equal(memberNames(set), tc.want) {
			t.Errorf("%s = %q, want %q", tc.ref, memberNames(set), tc.want)
		}
	}
}

func TestSetContentAndChange(t *testing.T) {
	t.Parallel()
	home, repo := expandRepo(t)
	ctx := context.Background()
	const at = "2026-10-15"
	refs := []string{"~/app/infra/*/values.yaml", "~/app main:infra/*/values.yaml"}
	read := func(ref string) (Content, SetChange) {
		t.Helper()
		p := NewProber()
		set, err := p.Expand(ctx, ref, t.TempDir(), home)
		if err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		return p.SetContent(ctx, set), p.SetChanged(ctx, set, at)
	}
	last := map[string]Content{}
	for _, ref := range refs {
		c, ch := read(ref)
		if !ValidHash(c.Hash) || ch.Via != "" || ch.Unresolved {
			t.Fatalf("%s: %+v %+v", ref, c, ch)
		}
		last[ref] = c
	}
	step := func(what, date string, files ...string) {
		t.Helper()
		commitAll(t, repo, date)
		for _, ref := range refs {
			c, ch := read(ref)
			if c.Hash == "" || c.Matches(last[ref].Hash) {
				t.Errorf("%s: %s: the hash did not change", what, ref)
			}
			last[ref] = c
			for i, f := range files {
				if len(ch.Files) != len(files) || filepath.Base(filepath.Dir(ch.Files[i])) != f {
					t.Errorf("%s: %s: changed %q, want %q", what, ref, ch.Files, files)
					break
				}
			}
			if ch.Via != ViaGit || ch.Date != date {
				t.Errorf("%s: %s: %+v", what, ref, ch)
			}
		}
	}
	testutil.WriteFile(t, repo, "infra/a/values.yaml", "v2\n")
	step("changed", "2026-10-20", "a")
	testutil.WriteFile(t, repo, "infra/c/values.yaml", "new\n")
	step("added", "2026-10-21", "a", "c")
	gitOn(t, repo, "2026-10-22", "rm", "--quiet", "infra/b/values.yaml")
	step("removed", "2026-10-22", "a", "c", "b")

	gitOn(t, repo, "2026-10-23", "rm", "--quiet", "infra/a/values.yaml", "infra/c/values.yaml")
	commitAll(t, repo, "2026-10-23")
	for _, ref := range refs {
		if c, ch := read(ref); !c.Missing || ch.Via != ViaMissing || !slices.Equal(ch.Files, []string{ref}) {
			t.Errorf("all matches gone: %s: %+v %+v", ref, c, ch)
		}
	}
}
