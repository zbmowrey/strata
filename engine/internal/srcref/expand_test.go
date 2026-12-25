package srcref

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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
	testutil.WriteFile(t, root, "plans/My plan.md", "p\n")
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
		{"notes/**", nil, []string{"notes/a.txt", "notes/b.txt"}},
		{"~/app/docs/*.md#Some heading: two", nil, []string{"~/app/docs/x.md", "~/app/docs/y.md"}},
		{"~/app/docs/{x,y}.md#Some heading (b)", nil, []string{"~/app/docs/x.md", "~/app/docs/y.md"}},
		{"plans/{My plan,gone}.md", nil, []string{"plans/My plan.md", "plans/gone.md"}},
		{"plans/{My plan,My gone}.md", ErrUnresolvable, nil}, // a path with a space must exist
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

// TestExpandInWorktree: a linked worktree of the instance (the garden's)
// names and hashes a set as the main work tree does, untracked files included.
func TestExpandInWorktree(t *testing.T) {
	t.Parallel()
	home, repo := expandRepo(t)
	testutil.WriteFile(t, repo, "state/old.txt", "old\n")
	commitAll(t, repo, "2026-10-02")
	gitOn(t, repo, "2026-10-03", "rm", "--quiet", "--cached", "state/old.txt")
	testutil.WriteFile(t, repo, ".gitignore", "state/\nlocal/\n")
	commitAll(t, repo, "2026-10-03")
	testutil.WriteFile(t, repo, "local/new.txt", "new\n")
	tree := filepath.Join(home, "trees", "garden")
	gitOn(t, repo, "2026-10-04", "worktree", "add", "--quiet", "-b", "garden", tree)
	ctx := context.Background()
	for _, ref := range []string{"docs/*.md", "~/app/docs/*.md", repo + "/docs/{x,y}.md", "~/app main:docs/*.md", ". main:docs/*.md", "state/*.txt", "local/*.txt", "state/**/*.txt", "infra/**/values.yaml"} {
		var hash string
		for _, root := range []string{repo, tree} {
			p := NewProber()
			set, err := p.Expand(ctx, ref, root, home)
			if err != nil {
				t.Errorf("%s in %s: %v", ref, filepath.Base(root), err)
				continue
			}
			c := p.SetContent(ctx, set)
			if c.Hash == "" || hash != "" && c.Hash != hash {
				t.Errorf("%s in %s: %+v, want hash %q; members %q", ref, filepath.Base(root), c, hash, memberNames(set))
			}
			hash = c.Hash
			if ch := p.SetChanged(ctx, set, "2030-01-01"); ch.Via != "" || ch.Unresolved {
				t.Errorf("%s in %s: %+v", ref, filepath.Base(root), ch)
			}
		}
	}
}

// TestExpandPresentFiles: an uncommitted deletion takes one file out of a
// glob, and the last one makes it gone.
func TestExpandPresentFiles(t *testing.T) {
	t.Parallel()
	home, repo := expandRepo(t)
	expand := func() Set {
		t.Helper()
		set, err := NewProber().Expand(context.Background(), "~/app/docs/*.md", home, home)
		if err != nil {
			t.Fatal(err)
		}
		return set
	}
	for _, f := range []string{"x.md", "y.md"} {
		if err := os.Remove(filepath.Join(repo, "docs", f)); err != nil {
			t.Fatal(err)
		}
		if set := expand(); f == "x.md" && (!slices.Equal(memberNames(set), []string{"~/app/docs/y.md"}) || len(set.Gone) > 0) {
			t.Errorf("one file deleted: %+v", set)
		} else if f == "y.md" && len(set.Gone) != 1 {
			t.Errorf("every file deleted: %+v", set)
		}
	}
}

// TestExpandDirectoriesAndNoCommits: a glob that matches only links to
// directories is not "missing", and a repository without a commit has no
// history to read.
func TestExpandDirectoriesAndNoCommits(t *testing.T) {
	t.Parallel()
	home, repo := expandRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, "skills"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../infra", filepath.Join(repo, "skills", "one")); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "2026-10-02")
	ctx := context.Background()
	if set, err := NewProber().Expand(ctx, "~/app/skills/*", home, home); !errors.Is(err, ErrUnresolvable) {
		t.Errorf("links to directories: %+v %v", set, err)
	}
	testutil.WriteFile(t, repo, "skills/note.txt", "untracked\n")
	if set, err := NewProber().Expand(ctx, "~/app/skills/*", home, home); err != nil || !slices.Equal(memberNames(set), []string{"~/app/skills/note.txt"}) {
		t.Errorf("an untracked file beside a link: %q %v", memberNames(set), err)
	}
	// Outside git a link back up the tree adds no members.
	testutil.WriteFile(t, home, "plain/sub/a.txt", "a\n")
	if err := os.Symlink(".", filepath.Join(home, "plain", "loop")); err != nil {
		t.Fatal(err)
	}
	if set, err := NewProber().Expand(ctx, "~/plain/**/*.txt", home, home); err != nil || len(set.Members) != 1 {
		t.Errorf("link loop: %q %v", memberNames(set), err)
	}
	fresh := filepath.Join(home, "fresh")
	testutil.WriteFile(t, fresh, "a.txt", "a\n")
	gitOn(t, fresh, "2026-10-01", "init", "--quiet", "-b", "main")
	p := NewProber()
	set, err := p.Expand(ctx, "~/fresh/*.txt", home, home)
	if ch := p.SetChanged(ctx, set, "2030-01-01"); err != nil || len(set.Members) != 1 || ch.Unresolved || ch.Via != "" {
		t.Errorf("no commit yet: %+v %v %+v", set, err, ch)
	}
}

// TestExpandGoneInLargeRepo: deleted matches are reported as gone although
// the search on disk hits its limit, and a dependency's file does not stand in.
func TestExpandGoneInLargeRepo(t *testing.T) {
	t.Parallel()
	home, repo := expandRepo(t)
	testutil.WriteFile(t, repo, ".gitignore", "node_modules/\nbuild/\n")
	commitAll(t, repo, "2026-10-02")
	testutil.WriteFile(t, repo, "node_modules/p/values.yaml", "vendor\n")
	gitOn(t, repo, "2026-10-03", "rm", "--quiet", "infra/a/values.yaml", "infra/b/values.yaml", "infra/b/deep/values.yaml")
	commitAll(t, repo, "2026-10-03")
	gone := func(what string) {
		t.Helper()
		set, err := NewProber().Expand(context.Background(), "~/app/**/values.yaml", home, home)
		if err != nil || len(set.Gone) != 1 || len(set.Members) != 0 {
			t.Errorf("%s: %+v %v", what, set, err)
		}
	}
	gone("small")
	for i := range maxOpens + 1 {
		if err := os.MkdirAll(filepath.Join(repo, "build", strconv.Itoa(i)), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	gone("large")
}

// TestExpandLinksAndLeftovers: "*" passes through links to directories, one
// deleted link among others is not "missing", and files that outlived their
// removal from git are not gone, however large the disk search gets.
func TestExpandLinksAndLeftovers(t *testing.T) {
	t.Parallel()
	home, repo := expandRepo(t)
	ctx := context.Background()
	link := func(target, name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	testutil.WriteFile(t, home, "store/a/SKILL.md", "a\n")
	testutil.WriteFile(t, home, "skills/b/SKILL.md", "b\n")
	link("../store/a", filepath.Join(home, "skills", "a"))
	set, err := NewProber().Expand(ctx, "~/skills/*/SKILL.md", home, home)
	if err != nil || !slices.Equal(memberNames(set), []string{"~/skills/a/SKILL.md", "~/skills/b/SKILL.md"}) {
		t.Errorf("a linked directory: %q %v", memberNames(set), err)
	}

	link("../infra", filepath.Join(repo, "ln", "one"))
	link("../docs", filepath.Join(repo, "ln", "two"))
	for i := range MaxSetFiles + 1 {
		testutil.WriteFile(t, repo, fmt.Sprintf("state/%d/r.md", i), "r\n")
	}
	commitAll(t, repo, "2026-10-02")
	gitOn(t, repo, "2026-10-03", "rm", "--quiet", "-r", "--cached", "state")
	testutil.WriteFile(t, repo, ".gitignore", "state/\n")
	commitAll(t, repo, "2026-10-03")
	tree := filepath.Join(home, "trees", "garden")
	gitOn(t, repo, "2026-10-04", "worktree", "add", "--quiet", "-b", "garden", tree)
	for _, root := range []string{repo, tree} {
		if set, err := NewProber().Expand(ctx, "state/*/r.md", root, home); !errors.Is(err, ErrTooMany) {
			t.Errorf("untracked leftovers in %s: %+v %v", filepath.Base(root), set.Gone, err)
		}
	}
	if err := os.Remove(filepath.Join(repo, "ln", "one")); err != nil {
		t.Fatal(err)
	}
	if set, err := NewProber().Expand(ctx, "~/app/ln/*", home, home); !errors.Is(err, ErrUnresolvable) {
		t.Errorf("one of two links deleted: %+v %v", set.Gone, err)
	}
}

// TestExpandGoneBeforePull: a garden worktree whose commit deleted every match
// reports them gone while the main work tree, not pulled yet, tracks them.
func TestExpandGoneBeforePull(t *testing.T) {
	t.Parallel()
	home, repo := expandRepo(t)
	tree := filepath.Join(home, "trees", "garden")
	gitOn(t, repo, "2026-10-02", "worktree", "add", "--quiet", "-b", "garden", tree)
	gitOn(t, tree, "2026-10-03", "rm", "--quiet", "-r", "docs")
	gitOn(t, tree, "2026-10-03", "commit", "--quiet", "-m", "rm")
	set, err := NewProber().Expand(context.Background(), "docs/*.md", tree, home)
	if err != nil || !slices.Equal(set.Gone, []string{"docs/*.md"}) {
		t.Errorf("Gone = %q, %v", set.Gone, err)
	}
}

func TestGlobDirBounds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for i := range maxOpens + 1 {
		if err := os.Mkdir(filepath.Join(dir, strconv.Itoa(i)), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := globDir(context.Background(), dir, "*/*.md"); !errors.Is(err, ErrTooMany) {
		t.Errorf("too many directories: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := globDir(ctx, dir, "*/*.md"); !errors.Is(err, ErrUnresolvable) {
		t.Errorf("cancelled: %v", err)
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
