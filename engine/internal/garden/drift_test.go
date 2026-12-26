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
	"github.com/zbmowrey/strata/engine/internal/srcref"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// gitOn runs git in dir with a fixed identity and commit date.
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
	if s := driftSrc(t, got["drift-glob"]); s["via"] != viaGit || s["last_change"] != "2026-11-03" || s["files"] != 1 {
		t.Errorf("a glob drifts when a file it matches does: %v", s)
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

// hashShardDoc is driftShardDoc with a recorded content hash per source.
func hashShardDoc(id string, refs ...[3]string) string {
	src := ""
	for _, r := range refs {
		src += fmt.Sprintf("  - { kind: file, ref: %q, at: %s, hash: %q }\n", r[0], r[1], r[2])
	}
	return fmt.Sprintf("---\nid: %s\ntitle: Drift probe %s\nsummary: Drift probe.\ntype: fact\ntags: [garden]\nstatus: active\ntrust: observed\ncreated: 2026-10-01\nupdated: 2026-10-01\nsources:\n%s---\nBody.\n", id, id, src)
}

// TestSourceDriftByHash: a source with a hash drifts exactly when the
// file's content differs — a same-day edit counts, a touch or a rewrite of
// the same bytes on a later day does not — and the date rule still governs
// sources without one.
func TestSourceDriftByHash(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	gitOn(t, repo, "2026-10-01", "init", "--quiet", "-b", "main")
	testutil.WriteFile(t, repo, "a.md", "v1\n")
	gitOn(t, repo, "2026-10-01", "add", "-A")
	gitOn(t, repo, "2026-10-01", "commit", "--quiet", "-m", "v1")

	inst, err := config.Open(testutil.CopyFixture(t, "instance-basic"), "")
	if err != nil {
		t.Fatal(err)
	}
	k := "knowledge/infra/drift/"
	same := testutil.WriteFile(t, inst.Root, "notes/same.md", "replicas: 2\n")
	edited := testutil.WriteFile(t, inst.Root, "notes/edited.md", "replicas: 2\n")
	h := srcref.HashBytes([]byte("replicas: 2\n"))
	v1 := srcref.HashBytes([]byte("v1\n"))
	// Touched a month after at, content identical: the date rule would flag it.
	later := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	if err := os.Chtimes(same, later, later); err != nil {
		t.Fatal(err)
	}
	// Edited on the at date itself: the date rule cannot see it.
	testutil.WriteFile(t, inst.Root, "notes/edited.md", "replicas: 3\n")
	atDay := time.Date(2026, 11, 1, 18, 0, 0, 0, time.Local)
	if err := os.Chtimes(edited, atDay, atDay); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, inst.Root, k+"hash-same.md", hashShardDoc("hash-same", [3]string{"notes/same.md", "2026-11-01", h}))
	testutil.WriteFile(t, inst.Root, k+"hash-edited.md", hashShardDoc("hash-edited", [3]string{"notes/edited.md (replicas)", "2026-11-01", h}))
	testutil.WriteFile(t, inst.Root, k+"date-same.md", driftShardDoc("date-same", [2]string{"notes/same.md", "2026-11-01"}))
	testutil.WriteFile(t, inst.Root, k+"date-edited.md", driftShardDoc("date-edited", [2]string{"notes/edited.md", "2026-11-01"}))
	testutil.WriteFile(t, inst.Root, k+"hash-rev.md", hashShardDoc("hash-rev", [3]string{repo + " main:a.md", "2026-10-01", v1}))
	testutil.WriteFile(t, inst.Root, k+"hash-gone.md", hashShardDoc("hash-gone", [3]string{"notes/gone.md", "2026-11-01", h}))
	testutil.WriteFile(t, inst.Root, k+"hash-dir.md", hashShardDoc("hash-dir", [3]string{"notes", "2026-11-01", h}))

	got := driftTasks(t, inst)
	if _, ok := got["hash-same"]; ok {
		t.Error("a touch (mtime only) must not drift a hashed source")
	}
	tk, ok := got["hash-edited"]
	if !ok {
		t.Fatalf("a same-day content change must drift a hashed source: %v", got)
	}
	if s := driftSrc(t, tk); s["via"] != viaHash || s["hash"] != h || s["current"] != srcref.HashBytes([]byte("replicas: 3\n")) || s["at"] != "2026-11-01" || tk.SuggestedAction != driftHashAction {
		t.Errorf("hash-edited: %v %q", s, tk.SuggestedAction)
	}
	if s := driftSrc(t, got["date-same"]); s["via"] != viaMtime || got["date-same"].SuggestedAction != driftAction {
		t.Errorf("without a hash the date rule applies: %v", s)
	}
	if _, ok := got["date-edited"]; ok {
		t.Error("without a hash a same-day change stays invisible")
	}
	if _, ok := got["hash-rev"]; ok {
		t.Error("the blob at the rev still matches")
	}
	if s := driftSrc(t, got["hash-gone"]); s["via"] != viaMissing {
		t.Errorf("a missing file drifts as before: %v", s)
	}
	if s := driftSrc(t, got["hash-dir"]); s["via"] != viaDir {
		t.Errorf("a directory where a hashed file was: %v", s)
	}

	// The rev moves on: the blob differs, on the at date or not.
	testutil.WriteFile(t, repo, "a.md", "v2\n")
	gitOn(t, repo, "2026-10-01", "commit", "--quiet", "-am", "v2")
	if s := driftSrc(t, driftTasks(t, inst)["hash-rev"]); s["via"] != viaHash {
		t.Errorf("hash-rev: %v", s)
	}
}

// TestSourceDriftFrontmatterOnly (R-83): a cited markdown file whose
// frontmatter changed (a normalize reordering verified_at, a stamp) while
// its body held is not drift, for a body hash, a raw-bytes hash recorded
// before v0.1.42 and a source without a hash; a body change still drifts
// under all three.
func TestSourceDriftFrontmatterOnly(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	v1 := "---\nid: s\nverified_at: 2026-10-01\ntitle: S\n---\nreplicas: 2\n"
	gitOn(t, repo, "2026-10-01", "init", "--quiet", "-b", "main")
	testutil.WriteFile(t, repo, "fm.md", v1)
	testutil.WriteFile(t, repo, "body.md", v1)
	gitOn(t, repo, "2026-10-01", "add", "-A")
	gitOn(t, repo, "2026-10-01", "commit", "--quiet", "-m", "v1")
	// fm.md: only the frontmatter moves (key order, as normalize does, and a new key).
	testutil.WriteFile(t, repo, "fm.md", "---\nid: s\ntitle: S\nverified_at: 2026-10-01\nupdated: 2026-11-03\n---\nreplicas: 2\n")
	// body.md: the claim changes (the planted real drift).
	testutil.WriteFile(t, repo, "body.md", "---\nid: s\nverified_at: 2026-10-01\ntitle: S\n---\nreplicas: 3\n")
	gitOn(t, repo, "2026-11-03", "commit", "--quiet", "-am", "v2")

	inst, err := config.Open(testutil.CopyFixture(t, "instance-basic"), "")
	if err != nil {
		t.Fatal(err)
	}
	k := "knowledge/infra/drift/"
	body := srcref.HashBytes([]byte("replicas: 2\n"))
	full := srcref.HashBytes([]byte(v1))
	for _, f := range []string{"fm", "body"} {
		ref := filepath.Join(repo, f+".md")
		testutil.WriteFile(t, inst.Root, k+f+"-bodyhash.md", hashShardDoc(f+"-bodyhash", [3]string{ref, "2026-10-01", body}))
		testutil.WriteFile(t, inst.Root, k+f+"-legacy.md", hashShardDoc(f+"-legacy", [3]string{ref, "2026-10-01", full}))
		testutil.WriteFile(t, inst.Root, k+f+"-date.md", driftShardDoc(f+"-date", [2]string{ref, "2026-10-01"}))
		testutil.WriteFile(t, inst.Root, k+f+"-rev.md", hashShardDoc(f+"-rev", [3]string{repo + " main:" + f + ".md", "2026-10-01", full}))
	}
	got := driftTasks(t, inst)
	for _, id := range []string{"fm-bodyhash", "fm-legacy", "fm-date", "fm-rev"} {
		if tk, ok := got[id]; ok {
			t.Errorf("%s: a frontmatter-only change must not drift: %v", id, tk.Evidence)
		}
	}
	for id, via := range map[string]string{"body-bodyhash": viaHash, "body-legacy": viaHash, "body-date": viaGit, "body-rev": viaHash} {
		tk, ok := got[id]
		if !ok {
			t.Errorf("%s: a body change must still drift", id)
			continue
		}
		if s := driftSrc(t, tk); s["via"] != via {
			t.Errorf("%s: via %v, want %s", id, s["via"], via)
		}
	}
}

// TestSourceDriftRefForms: "<path>@<sha>" is checked as the working-tree
// file (not reported missing), and "<name>@<semver>:<path>" is a published
// package version that never drifts and is never listed as unresolved.
func TestSourceDriftRefForms(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	gitOn(t, repo, "2026-10-01", "init", "--quiet", "-b", "main")
	testutil.WriteFile(t, repo, "docs/a.md", "v1\n")
	testutil.WriteFile(t, repo, "docs/b.md", "v1\n")
	gitOn(t, repo, "2026-10-01", "add", "-A")
	gitOn(t, repo, "2026-10-01", "commit", "--quiet", "-m", "v1")
	testutil.WriteFile(t, repo, "docs/b.md", "v2\n")
	gitOn(t, repo, "2026-11-03", "commit", "--quiet", "-am", "v2")

	inst, err := config.Open(testutil.CopyFixture(t, "instance-basic"), "")
	if err != nil {
		t.Fatal(err)
	}
	k := "knowledge/infra/drift/"
	a, b := filepath.Join(repo, "docs", "a.md"), filepath.Join(repo, "docs", "b.md")
	testutil.WriteFile(t, inst.Root, k+"pin-same.md", driftShardDoc("pin-same", [2]string{a + "@f509f54", "2026-10-15"}))
	testutil.WriteFile(t, inst.Root, k+"pin-changed.md", driftShardDoc("pin-changed", [2]string{b + "@f509f54 (v1)", "2026-10-15"}))
	testutil.WriteFile(t, inst.Root, k+"pin-gone.md", driftShardDoc("pin-gone", [2]string{filepath.Join(repo, "docs", "gone.md") + "@f509f54", "2026-10-15"}))
	testutil.WriteFile(t, inst.Root, k+"pin-hash.md", hashShardDoc("pin-hash", [3]string{a + "@f509f54", "2026-10-15", srcref.HashBytes([]byte("v1\n"))}))
	testutil.WriteFile(t, inst.Root, k+"pkg-only.md", driftShardDoc("pkg-only",
		[2]string{"laravel-rust@0.1.4:src/foo.rs", "2026-10-15"}, [2]string{"laravel-rust@0.1.4:src/bar.rs:3-9 (args)", ""}))
	testutil.WriteFile(t, inst.Root, k+"pkg-mixed.md", driftShardDoc("pkg-mixed",
		[2]string{"laravel-rust@0.1.4:src/foo.rs", "2026-10-15"}, [2]string{b, "2026-10-15"}))
	// An existing directory named like a package version is still a path.
	testutil.WriteFile(t, inst.Root, "vendored@1.2.3/keep.md", "keep\n")
	testutil.WriteFile(t, inst.Root, k+"dir-named.md", driftShardDoc("dir-named", [2]string{"vendored@1.2.3:src/a.rs", "2026-10-15"}))

	got := driftTasks(t, inst)
	for _, id := range []string{"pin-same", "pin-hash", "pkg-only"} {
		if tk, ok := got[id]; ok {
			t.Errorf("%s: no drift expected: %v", id, tk.Evidence)
		}
	}
	if s := driftSrc(t, got["pin-changed"]); s["via"] != viaGit || s["last_change"] != "2026-11-03" {
		t.Errorf("pin-changed: %v", s)
	}
	if s := driftSrc(t, got["pin-gone"]); s["via"] != viaMissing {
		t.Errorf("pin-gone: %v", s)
	}
	mixed := got["pkg-mixed"]
	if s := driftSrc(t, mixed); s[evRef] != b || mixed.Evidence["unresolved"] != nil {
		t.Errorf("pkg-mixed: only the file source drifts, nothing unresolved: %v", mixed.Evidence)
	}
	if s := driftSrc(t, got["dir-named"]); s["via"] != viaMissing {
		t.Errorf("dir-named: a path inside the instance, as before: %v", s)
	}
}
