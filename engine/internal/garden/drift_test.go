package garden

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/gitenv"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestParseFileRef(t *testing.T) {
	t.Parallel()
	root, home := "/inst", "/home/u"
	for _, tc := range []struct {
		ref  string
		want fileRef
		ok   bool
	}{
		{"README.md", fileRef{Path: "/inst/README.md"}, true},
		{"docs/a.md#usage", fileRef{Path: "/inst/docs/a.md"}, true},
		{"engine/x.go:12", fileRef{Path: "/inst/engine/x.go"}, true},
		{"engine/x.go:12-40", fileRef{Path: "/inst/engine/x.go"}, true},
		{"docs/a.md (Usage; rule 3)", fileRef{Path: "/inst/docs/a.md"}, true},
		{"/etc/hosts", fileRef{Path: "/etc/hosts"}, true},
		{"~/code/nas/CLAUDE.md (rules 1-4)", fileRef{Path: "/home/u/code/nas/CLAUDE.md"}, true},
		{"~/code/k8s origin/main:docs/nas.md", fileRef{Repo: "/home/u/code/k8s", Rev: "origin/main", Path: "docs/nas.md"}, true},
		{"~/code/k8s origin/main:docs/nas.md (NFS Exports)", fileRef{Repo: "/home/u/code/k8s", Rev: "origin/main", Path: "docs/nas.md"}, true},
		{"~/code/k8s HEAD~2:src/a.go:10-20", fileRef{Repo: "/home/u/code/k8s", Rev: "HEAD~2", Path: "src/a.go"}, true},
		// A commit sha is ignored: the working-tree file is read.
		{"~/code/tube@f509f54:docs/spec/a.md", fileRef{Path: "/home/u/code/tube/docs/spec/a.md"}, true},
		{"~/code/tube@f509f54:src/a.ts:10-20 (route)", fileRef{Path: "/home/u/code/tube/src/a.ts"}, true},
		{"~/code/k8s 2080a8f:docs/cnpg.md", fileRef{Path: "/home/u/code/k8s/docs/cnpg.md"}, true},
		{"~/code/k8s 2080a8f0c3d1e9f4b6a7c8d9e0f1a2b3c4d5e6f7:docs/cnpg.md", fileRef{Path: "/home/u/code/k8s/docs/cnpg.md"}, true},
		// Skipped: globs, brace lists, placeholders, free text, a rev-less dir+path.
		{"~/code/k8s origin/main:infra/**/values.yaml", fileRef{}, false},
		{"~/code/{flix/.env.example,tube/CLAUDE.md}", fileRef{}, false},
		{"~/code/<app>/phpstan.neon for each app", fileRef{}, false},
		{"~/code/flix/CLAUDE.md (rules) and .env.example", fileRef{}, false},
		{"~/code/strata engine/internal/index/refresh.go", fileRef{}, false},
		{"~other/x.md", fileRef{}, false},
		{"", fileRef{}, false},
	} {
		got, ok := parseFileRef(tc.ref, root, home)
		if ok != tc.ok || got != tc.want {
			t.Errorf("parseFileRef(%q) = %+v, %v; want %+v, %v", tc.ref, got, ok, tc.want, tc.ok)
		}
	}
}

// gitOn runs git in dir with a fixed identity and commit date.
func gitOn(t *testing.T, dir, date string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	stamp := date + "T12:00:00"
	cmd.Env = append(gitenv.Clean(os.Environ()), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@example.com", "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func driftShardDoc(id string, refs ...[2]string) string {
	src := ""
	for _, r := range refs {
		src += fmt.Sprintf("  - { kind: file, ref: %q, at: %s }\n", r[0], r[1])
	}
	return fmt.Sprintf("---\nid: %s\ntitle: Drift probe %s\nsummary: Drift probe.\ntype: fact\ntags: [garden]\nstatus: active\ntrust: observed\ncreated: 2026-10-01\nupdated: 2026-10-01\nsources:\n%s---\nBody.\n", id, id, src)
}

func driftTasks(t *testing.T, inst *config.Instance) map[string]Task {
	t.Helper()
	p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Task{}
	for _, tk := range p.Tasks {
		if tk.Type == ReverifyDrift {
			out[tk.Targets[0]] = tk
		}
	}
	return out
}

func driftSrc(t *testing.T, tk Task) map[string]any {
	t.Helper()
	srcs, _ := tk.Evidence["sources"].([]map[string]any)
	if len(srcs) != 1 {
		t.Fatalf("%s: want one drifted source, got %v", tk.ID, tk.Evidence)
	}
	return srcs[0]
}

func TestSourceDrift(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	gitOn(t, repo, "2026-10-01", "init", "--quiet", "-b", "main")
	testutil.WriteFile(t, repo, "docs/a.md", "v1\n")
	gitOn(t, repo, "2026-10-01", "add", "-A")
	gitOn(t, repo, "2026-10-01", "commit", "--quiet", "-m", "v1")
	testutil.WriteFile(t, repo, "docs/a.md", "v2\n")
	gitOn(t, repo, "2026-11-03", "commit", "--quiet", "-am", "v2")

	inst, err := config.Open(testutil.CopyFixture(t, "instance-basic"), "")
	if err != nil {
		t.Fatal(err)
	}
	k := "knowledge/infra/drift/"
	abs := filepath.Join(repo, "docs", "a.md")
	testutil.WriteFile(t, inst.Root, k+"drift-abs.md", driftShardDoc("drift-abs", [2]string{abs + "#v", "2026-10-15"}))
	testutil.WriteFile(t, inst.Root, k+"drift-rev.md", driftShardDoc("drift-rev", [2]string{repo + " main:docs/a.md (v2)", "2026-11-03"}))
	testutil.WriteFile(t, inst.Root, k+"drift-glob.md", driftShardDoc("drift-glob", [2]string{repo + " main:docs/*.md", "2026-01-01"}))
	local := testutil.WriteFile(t, inst.Root, "notes/local.md", "local\n")
	nov2 := time.Date(2026, 11, 2, 12, 0, 0, 0, time.Local)
	if err := os.Chtimes(local, nov2, nov2); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, inst.Root, k+"drift-local.md", driftShardDoc("drift-local", [2]string{"notes/local.md:3", "2026-11-01"}))

	got := driftTasks(t, inst)
	tk, ok := got["drift-abs"]
	if !ok {
		t.Fatalf("no drift task for a file committed after at: %v", got)
	}
	if s := driftSrc(t, tk); s["via"] != viaGit || s["last_change"] != "2026-11-03" || s["at"] != "2026-10-15" || tk.Risk != Medium || tk.Class != ClassValidation {
		t.Errorf("drift-abs: %+v %v", tk, s)
	}
	if _, ok := got["drift-rev"]; ok {
		t.Error("a change on the at date itself is not drift")
	}
	if _, ok := got["drift-glob"]; ok {
		t.Error("glob refs are skipped, never flagged")
	}
	if s := driftSrc(t, got["drift-local"]); s["via"] != viaMtime || s["last_change"] != "2026-11-02" {
		t.Errorf("non-git file should drift by mtime: %v", s)
	}

	// Re-verified: bumping at clears the task.
	testutil.WriteFile(t, inst.Root, k+"drift-abs.md", driftShardDoc("drift-abs", [2]string{abs, "2026-11-03"}))
	if _, ok := driftTasks(t, inst)["drift-abs"]; ok {
		t.Error("bumped at should clear the drift task")
	}

	// Deleted: missing on disk and at the rev.
	gitOn(t, repo, "2026-11-04", "rm", "--quiet", "docs/a.md")
	gitOn(t, repo, "2026-11-04", "commit", "--quiet", "-m", "rm")
	got = driftTasks(t, inst)
	for _, id := range []string{"drift-abs", "drift-rev"} {
		s := driftSrc(t, got[id])
		if s["via"] != viaMissing || s["last_change"] != nil {
			t.Errorf("%s: deleted file should be missing: %v", id, s)
		}
	}

	// Off switch.
	inst.Config.Garden.SourceDrift = false
	if got := driftTasks(t, inst); len(got) != 0 {
		t.Errorf("source_drift = false still planned %d drift tasks", len(got))
	}
}
