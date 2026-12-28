package fsutil

import (
	"os"
	"path/filepath"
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
