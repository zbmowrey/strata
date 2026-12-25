package srcref

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/gitenv"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func gitOn(t *testing.T, dir, date string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	stamp := date + "T12:00:00"
	cmd.Env = append(gitenv.Clean(os.Environ()), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@example.com", "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestHash(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := testutil.WriteFile(t, dir, "a.txt", "replicas: 2\n")
	h, err := HashFile(p)
	if err != nil || h != HashBytes([]byte("replicas: 2\n")) || !ValidHash(h) {
		t.Fatalf("HashFile = %q, %v", h, err)
	}
	if h == HashBytes([]byte("replicas: 3\n")) {
		t.Error("different content, same hash")
	}
	if _, err := HashFile(filepath.Join(dir, "none")); err == nil {
		t.Error("missing file should fail")
	}
	for _, bad := range []string{"", "xxh3:", "xxh3:ABCDEF0123456789", "sha256:0123456789abcdef", "0123456789abcdef", "xxh3:0123456789abcdef0"} {
		if ValidHash(bad) {
			t.Errorf("ValidHash(%q)", bad)
		}
	}
}

func TestProber(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	gitOn(t, repo, "2026-10-01", "init", "--quiet", "-b", "main")
	testutil.WriteFile(t, repo, "docs/a.md", "v1\n")
	gitOn(t, repo, "2026-10-01", "add", "-A")
	gitOn(t, repo, "2026-10-01", "commit", "--quiet", "-m", "v1")
	file := testutil.WriteFile(t, repo, "docs/a.md", "v2 uncommitted\n")
	p := NewProber()
	ctx := context.Background()

	// Working tree: the file as it is on disk; a rev ref: the committed blob.
	if c := p.Content(ctx, Ref{Path: file}); c.Hash != HashBytes([]byte("v2 uncommitted\n")) {
		t.Errorf("working tree: %+v", c)
	}
	if c := p.Content(ctx, Ref{Repo: repo, Rev: "main", Path: "docs/a.md"}); c.Hash != HashBytes([]byte("v1\n")) {
		t.Errorf("rev: %+v", c)
	}
	for name, tc := range map[string]struct {
		ref  Ref
		want Content
	}{
		"missing file": {Ref{Path: filepath.Join(repo, "none.md")}, Content{Missing: true}},
		"directory":    {Ref{Path: filepath.Join(repo, "docs")}, Content{Dir: true}},
		"missing blob": {Ref{Repo: repo, Rev: "main", Path: "none.md"}, Content{Missing: true}},
		"tree":         {Ref{Repo: repo, Rev: "main", Path: "docs"}, Content{Dir: true}},
		"unknown rev":  {Ref{Repo: repo, Rev: "nope", Path: "docs/a.md"}, Content{Unresolved: true}},
		"no repo":      {Ref{Repo: filepath.Join(repo, "gone"), Rev: "main", Path: "a"}, Content{Unresolved: true}},
		"not a repo":   {Ref{Repo: t.TempDir(), Rev: "main", Path: "a"}, Content{Unresolved: true}},
	} {
		if got := p.Content(ctx, tc.ref); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}

	if c := p.LastChange(ctx, Ref{Path: file}); c != (Change{Date: "2026-10-01", Via: ViaGit}) {
		t.Errorf("git date: %+v", c)
	}
	if c := p.LastChange(ctx, Ref{Repo: repo, Rev: "main", Path: "docs/a.md"}); c != (Change{Date: "2026-10-01", Via: ViaGit}) {
		t.Errorf("rev date: %+v", c)
	}
	if c := p.LastChange(ctx, Ref{Repo: repo, Rev: "main", Path: "none.md"}); c.Via != ViaMissing {
		t.Errorf("rev missing: %+v", c)
	}
	if c := p.LastChange(ctx, Ref{Repo: repo, Rev: "nope", Path: "docs/a.md"}); !c.Unresolved {
		t.Errorf("unknown rev: %+v", c)
	}
	if c := p.LastChange(ctx, Ref{Path: filepath.Join(repo, "none.md")}); c.Via != ViaMissing {
		t.Errorf("missing: %+v", c)
	}
	plain := testutil.WriteFile(t, t.TempDir(), "x.txt", "x\n")
	day := time.Date(2026, 11, 2, 12, 0, 0, 0, time.Local)
	if err := os.Chtimes(plain, day, day); err != nil {
		t.Fatal(err)
	}
	if c := p.LastChange(ctx, Ref{Path: plain}); c != (Change{Date: "2026-11-02", Via: ViaMtime}) {
		t.Errorf("mtime: %+v", c)
	}
}

// TestBody (R-83): only a markdown file's frontmatter is left out of its
// source hash; a YAML file that opens with "---" is hashed whole.
func TestBody(t *testing.T) {
	t.Parallel()
	md := "---\nverified_at: 2026-10-01\n---\nclaim\n"
	for name, tc := range map[string]struct{ file, raw, want string }{
		"markdown":        {"a.md", md, "claim\n"},
		"markdown upper":  {"A.MD", md, "claim\n"},
		"no frontmatter":  {"a.md", "claim\n", "claim\n"},
		"unterminated":    {"a.md", "---\nx: 1\nclaim\n", "---\nx: 1\nclaim\n"},
		"bad yaml":        {"a.md", "---\nx: [\n---\nclaim\n", "claim\n"},
		"yaml document":   {"a.yaml", md, md},
		"other extension": {"a.txt", md, md},
	} {
		if got := string(Body(tc.file, []byte(tc.raw))); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	c := Content{Hash: HashBytes([]byte("claim\n")), Full: HashBytes([]byte(md))}
	if !c.Matches(c.Hash) || !c.Matches(c.Full) || c.Matches(HashBytes([]byte("other"))) || c.Matches("") || (Content{Missing: true}).Matches("") {
		t.Errorf("Matches: %+v", c)
	}
}

// TestBodyUnchanged (R-83): a frontmatter-only change is found in history
// for a body hash, a raw-bytes hash and a date; a body change, a non-markdown
// file, a file outside git and an unknown hash are not discounted.
func TestBodyUnchanged(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	v1 := "---\nverified_at: 2026-10-01\n---\nclaim\n"
	gitOn(t, repo, "2026-10-01", "init", "--quiet", "-b", "main")
	testutil.WriteFile(t, repo, "fm.md", v1)
	testutil.WriteFile(t, repo, "body.md", v1)
	testutil.WriteFile(t, repo, "a.yaml", v1)
	gitOn(t, repo, "2026-10-01", "add", "-A")
	gitOn(t, repo, "2026-10-01", "commit", "--quiet", "-m", "v1")
	fm := testutil.WriteFile(t, repo, "fm.md", "---\nverified_at: 2026-11-03\n---\nclaim\n")
	body := testutil.WriteFile(t, repo, "body.md", "---\nverified_at: 2026-10-01\n---\nchanged\n")
	yaml := testutil.WriteFile(t, repo, "a.yaml", "---\nverified_at: 2026-11-03\n---\nclaim\n")
	gitOn(t, repo, "2026-11-03", "commit", "--quiet", "-am", "v2")
	outside := testutil.WriteFile(t, t.TempDir(), "x.md", v1)

	p := NewProber()
	ctx := context.Background()
	bodyHash, full := HashBytes([]byte("claim\n")), HashBytes([]byte(v1))
	for name, tc := range map[string]struct {
		ref      Ref
		hash, at string
		want     bool
	}{
		"body hash":        {Ref{Path: fm}, bodyHash, "2026-10-01", true},
		"raw hash":         {Ref{Path: fm}, full, "2026-10-01", true},
		"date":             {Ref{Path: fm}, "", "2026-10-01", true},
		"rev ref":          {Ref{Repo: repo, Rev: "main", Path: "fm.md"}, full, "2026-10-01", true},
		"body changed":     {Ref{Path: body}, full, "2026-10-01", false},
		"body changed, at": {Ref{Path: body}, "", "2026-10-01", false},
		"yaml":             {Ref{Path: yaml}, full, "2026-10-01", false},
		"outside git":      {Ref{Path: outside}, HashBytes([]byte("old")), "2026-10-01", false},
		"unknown hash":     {Ref{Path: fm}, HashBytes([]byte("never")), "2026-10-01", false},
		"before history":   {Ref{Path: fm}, "", "2026-09-01", false},
		"unknown rev":      {Ref{Repo: repo, Rev: "nope", Path: "fm.md"}, full, "2026-10-01", false},
		"missing":          {Ref{Path: filepath.Join(repo, "gone.md")}, full, "2026-10-01", false},
	} {
		if got := p.BodyUnchanged(ctx, tc.ref, tc.hash, tc.at); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	if h, f, err := HashFileBoth(fm); err != nil || h != bodyHash || f == h {
		t.Errorf("HashFileBoth: %q %q %v", h, f, err)
	}
	if _, _, err := HashFileBoth(filepath.Join(repo, "gone.md")); err == nil {
		t.Error("HashFileBoth: missing file should fail")
	}
}
