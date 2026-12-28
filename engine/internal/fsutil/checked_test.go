package fsutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestChangedClaim(t *testing.T) {
	t.Parallel()
	for _, recreated := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "inbox.md")
		claim := path + ".claim"
		want := []byte("original")
		if err := os.WriteFile(path, want, 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path, claim); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(claim, []byte("edited"), 0o600); err != nil {
			t.Fatal(err)
		}
		saved := path
		if recreated {
			if err := os.WriteFile(path, []byte("recreated"), 0o600); err != nil {
				t.Fatal(err)
			}
			saved = claim
		}
		if err := finishClaim(path, claim, want, info); err == nil {
			t.Fatal("accepted changed claim")
		}
		if got, err := os.ReadFile(saved); err != nil || string(got) != "edited" {
			t.Fatalf("lost edit: %q %v", got, err)
		}
		if recreated {
			if got, err := os.ReadFile(path); err != nil || string(got) != "recreated" {
				t.Fatalf("lost recreation: %q %v", got, err)
			}
		}
	}
}

func TestRecreatedInput(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "inbox.md")
	raw := []byte("same bytes")
	if err := CreateAtomic(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceChecked(path, raw, []byte("later"), info); err == nil {
		t.Fatal("deferred replacement")
	}
	if err := RemoveChecked(path, raw, info); err == nil {
		t.Fatal("deleted replacement")
	}
	if err := CheckSnapshot(path, raw, nil); err != nil {
		t.Fatal(err)
	}
}

func TestExclusiveRename(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no exclusive rename")
	}
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "stage"), filepath.Join(dir, "item")
	if err := os.WriteFile(src, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := renameExclusive(src, dst); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := renameExclusive(src, dst); err == nil {
		t.Fatal("replaced existing destination")
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "first" {
		t.Fatalf("unexpected destination %s: %v", got, err)
	}
}

func TestReplaceChecked(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "draft.md")
	writeRecoveryFile(t, dir, "draft.md", "before")
	original, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	// An editor changes the bytes while retaining the inode.
	writeRecoveryFile(t, dir, "draft.md", "editor's text")
	if err := ReplaceChecked(path, []byte("before"), []byte("replacement"), original); err == nil {
		t.Fatal("stale replacement succeeded")
	}
	assertRecoveryFile(t, dir, "draft.md", "editor's text")

	// The same pathname and bytes can also be backed by a different inode.
	if err := os.Rename(path, filepath.Join(dir, "original.md")); err != nil {
		t.Fatal(err)
	}
	writeRecoveryFile(t, dir, "draft.md", "editor's text")
	if err := ReplaceChecked(path, []byte("editor's text"), []byte("replacement"), original); err == nil {
		t.Fatal("replacement of a different inode succeeded")
	}
	assertRecoveryFile(t, dir, "draft.md", "editor's text")
	current, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := ReplaceChecked(path, []byte("editor's text"), []byte("replacement"), current); err != nil {
		t.Fatal(err)
	}
	assertRecoveryFile(t, dir, "draft.md", "replacement")
	assertRecoveryFile(t, dir, "original.md", "editor's text")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("staging files remained: %v, %v", entries, err)
	}
}
