package garden

import (
	"testing"

	"github.com/zbmowrey/strata/engine/internal/telemetry"
)

// A search of modules only is no evidence of a gap in this instance.
func TestSearchedHere(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		event  string
		stores []any
		want   bool
	}{
		"plain":            {event: "search", want: true},
		"module only":      {event: "search", stores: []any{"pool"}},
		"local and module": {event: "search", stores: []any{"local", "pool"}, want: true},
		"not a search":     {event: "show"},
	} {
		fields := map[string]any{}
		if tc.stores != nil {
			fields["modules"] = tc.stores
		}
		if got := searchedHere(telemetry.Record{Name: tc.event, Fields: fields}); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
