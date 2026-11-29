package index

import (
	"context"
	"errors"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestIsCorrupt(t *testing.T) {
	t.Parallel()
	for msg, want := range map[string]bool{
		"search: database disk image is malformed (11)": true,
		"file is not a database (26)":                   true,
		"no such table: docs":                           false,
	} {
		if got := IsCorrupt(errors.New(msg)); got != want {
			t.Fatalf("IsCorrupt(%q) = %v", msg, got)
		}
	}
	if IsCorrupt(nil) {
		t.Fatal("nil is not corrupt")
	}
}

// TestHealedRebuildsAndRetries checks that a corrupt-index failure triggers
// one rebuild and one retry, and that other errors pass through untouched.
func TestHealedRebuildsAndRetries(t *testing.T) {
	t.Parallel()
	ix, _ := mustOpen(t, openInst(t, testutil.CopyFixture(t, "instance-basic")), Options{})
	t.Cleanup(func() { _ = ix.Close() })
	calls := 0
	healed, err := ix.Healed(context.Background(), func() error {
		calls++
		if calls == 1 {
			return errors.New("search: database disk image is malformed (11)")
		}
		var n int
		return ix.DB().QueryRowContext(context.Background(), "SELECT count(*) FROM docs").Scan(&n)
	})
	if err != nil || !healed || calls != 2 {
		t.Fatalf("healed=%v calls=%d err=%v", healed, calls, err)
	}
	other := errors.New("boom")
	healed, err = ix.Healed(context.Background(), func() error { return other })
	if healed || !errors.Is(err, other) {
		t.Fatalf("non-corrupt error must pass through: healed=%v err=%v", healed, err)
	}
}
