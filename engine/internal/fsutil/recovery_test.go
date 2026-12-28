package fsutil

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRecoverInboxLeavesMalformedClaims(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	names := []string{
		"..draft.md.claim-42",
		".draft.md.claim-",
		".draft.md.claim-042",
		".draft.md.claim-42.bak",
		".draft.md.claim-4294967296",
		".draft.md.claim-malformed",
		".md.claim-malformed",
	}
	for _, name := range names {
		writeRecoveryFile(t, dir, name, "manual evidence")
	}

	RecoverInbox(dir)

	if got := InboxRemnants(dir); !slices.Equal(got, names) {
		t.Errorf("remnants = %q, want %q", got, names)
	}
	for _, name := range names {
		assertRecoveryFile(t, dir, name, "manual evidence")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(names) {
		t.Fatalf("unexpected directory contents: %v, %v", entries, err)
	}
}

func TestRecoverInboxUnlinksAlreadyPublishedClaim(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	claim := ".draft.md.claim-42"
	writeRecoveryFile(t, dir, claim, "displaced evidence")
	if err := os.Link(filepath.Join(dir, claim), filepath.Join(dir, "draft-3.md")); err != nil {
		t.Fatal(err)
	}
	// The original path can be free again if a prior collision was removed.
	RecoverInbox(dir)
	RecoverInbox(dir)

	assertRecoveryFile(t, dir, "draft-3.md", "displaced evidence")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("want only the previously published name, got %v, %v", entries, err)
	}
}

func TestRecoverInboxKeepsUnpublishedEvidence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeRecoveryFile(t, dir, "draft.md", "same bytes")
	writeRecoveryFile(t, dir, ".draft.md.claim-4294967295", "same bytes")
	writeRecoveryFile(t, dir, ".notes.md.claim-old.md.claim-0", "compound base")
	writeRecoveryFile(t, dir, ".empty.md.claim-7", "")
	writeRecoveryFile(t, dir, ".capture.tmp-12", "unpublished")
	if err := os.Symlink("draft.md", filepath.Join(dir, ".link.md.claim-9")); err != nil {
		t.Fatal(err)
	}

	RecoverInbox(dir)

	assertRecoveryFile(t, dir, "draft.md", "same bytes")
	assertRecoveryFile(t, dir, "draft-2.md", "same bytes")
	assertRecoveryFile(t, dir, "notes.md.claim-old.md", "compound base")
	assertRecoveryFile(t, dir, ".empty.md.claim-7", "")
	assertRecoveryFile(t, dir, ".capture.tmp-12", "unpublished")
	if got, err := os.Readlink(filepath.Join(dir, ".link.md.claim-9")); err != nil || got != "draft.md" {
		t.Fatalf("symlink = %q, %v", got, err)
	}
	want := []string{".capture.tmp-12", ".empty.md.claim-7", ".link.md.claim-9"}
	if got := InboxRemnants(dir); !slices.Equal(got, want) {
		t.Fatalf("remnants = %q, want %q", got, want)
	}
}

func writeRecoveryFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertRecoveryFile(t *testing.T, dir, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(got) != want {
		t.Errorf("%s = %q, %v, want %q", name, got, err, want)
	}
}
