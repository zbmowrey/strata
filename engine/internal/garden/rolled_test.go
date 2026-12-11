package garden

import (
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/telemetry"
)

// Usage past the telemetry retention survives as per-day counts; the cold
// and idle windows read them, so a retention shorter than a window does not
// switch the analysis off or make every old shard look unused.
func TestUsageFromRolledDays(t *testing.T) {
	t.Parallel()
	today := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	day := func(ago int, shown, surfaced string) telemetry.RolledDay {
		return telemetry.RolledDay{Day: today.AddDate(0, 0, -ago), DayCounts: &telemetry.DayCounts{
			Shown: map[string]int{shown: 1}, Surfaced: map[string]int{surfaced: 2},
		}}
	}
	r := &run{today: today, rolled: []telemetry.RolledDay{day(200, "too-old", "too-old-2"), day(120, "shown", "surfaced")}, tel: []telemetry.Record{
		{Name: "show", Time: today.AddDate(0, 0, -30), Fields: map[string]any{"ids": []any{"recent"}}},
		{Name: "search", Time: today.AddDate(0, 0, -20), Fields: map[string]any{"top_ids": []any{"listed"}}},
	}}
	cutoff := today.AddDate(0, 0, -180)
	if !r.telemetrySince(cutoff) {
		t.Fatal("rolled days reach past the cutoff")
	}
	seen := r.seenSince(cutoff)
	for _, id := range []string{"shown", "surfaced", "recent", "listed"} {
		if !seen[id] {
			t.Errorf("%s not seen", id)
		}
	}
	if seen["too-old"] || seen["too-old-2"] || len(seen) != 4 {
		t.Errorf("seen %v", seen)
	}
	r.rolled = nil
	if r.telemetrySince(cutoff) {
		t.Fatal("30 days of raw events do not cover 180")
	}
}
