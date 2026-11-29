package cli

import (
	"slices"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/search"
)

func TestExpiredMarkers(t *testing.T) {
	t.Parallel()
	h := search.Hit{ID: "q", Title: "Quota", Summary: "Quota is 40.", Expires: "2026-06-30", Expired: true}
	if got := hitText(h); got != "(expired 2026-06-30) Quota — Quota is 40." {
		t.Errorf("search line: %q", got)
	}
	h.Expired = false
	if got := hitText(h); got != "Quota — Quota is 40." {
		t.Errorf("unexpired search line: %q", got)
	}
	d := search.ShownDoc{ID: "q", Status: "active", Expires: "2026-06-30", Expired: true}
	if got := showMarkers(d); !slices.Equal(got, []string{"[expired 2026-06-30]"}) {
		t.Errorf("show markers: %v", got)
	}
}
