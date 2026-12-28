package gates

import (
	"fmt"
	"slices"
)

// SwitchedOff lists, one phrase per gate, the gates that before enforces and
// after no longer does: removed (or renamed), disabled, made advisory, no
// longer blocking on a timeout, or dropped from a stage. Narrower globs and other settings are not judged.
func SwitchedOff(before, after *Config) []string {
	var out []string
	for i := range before.Gates {
		b := &before.Gates[i]
		if b.Disabled {
			continue
		}
		a, ok := after.Get(b.ID)
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("removes gate %q", b.ID))
			continue
		case a.Disabled:
			out = append(out, fmt.Sprintf("disables gate %q", b.ID))
			continue
		case b.IsBlocking() && !a.IsBlocking():
			out = append(out, fmt.Sprintf("makes gate %q advisory", b.ID))
		case b.TimeoutBlocks && !a.TimeoutBlocks:
			out = append(out, fmt.Sprintf("lets gate %q pass on a timeout", b.ID))
		}
		for _, s := range b.Stages {
			if !slices.Contains(a.Stages, s) {
				out = append(out, fmt.Sprintf("takes gate %q out of stage %s", b.ID, s))
			}
		}
	}
	return out
}
