package knowledge

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A renamed shard keeps its departs_from entries: only the key changes; the
// order, comments, quoting and values stay as the author wrote them.
func TestMoveRewritesDepartures(t *testing.T) {
	t.Parallel()
	const what = "{reason: contract, what: no pool here}"
	for name, c := range map[string]struct{ in, want string }{
		"block": {
			"departs_from:\n  deploy-flow: " + what + " # first\n  # why: legacy\n  postgres-connection-pool:\n    reason: contract # agreed\n    what: no pool here",
			"departs_from:\n  deploy-flow: " + what + " # first\n  # why: legacy\n  pg-connection-pool:\n    reason: contract # agreed\n    what: no pool here",
		},
		"flow": {
			"departs_from: {deploy-flow: {reason: contract, what: \"é, ok\"}, postgres-connection-pool: " + what + "}",
			"departs_from: {deploy-flow: {reason: contract, what: \"é, ok\"}, pg-connection-pool: " + what + "}",
		},
		"double quoted": {"departs_from:\n  \"postgres-connection-pool\": " + what, "departs_from:\n  \"pg-connection-pool\": " + what},
		"single quoted": {"departs_from:\n  'postgres-connection-pool' : " + what, "departs_from:\n  'pg-connection-pool' : " + what},
		"named in a comment and a value first": {
			"departs_from:\n# postgres-connection-pool: see below\n  deploy-flow: {reason: contract, what: \"postgres-connection-pool: off\"}\n  postgres-connection-pool: " + what,
			"departs_from:\n# postgres-connection-pool: see below\n  deploy-flow: {reason: contract, what: \"postgres-connection-pool: off\"}\n  pg-connection-pool: " + what,
		},
		"longer id first": {
			"departs_from:\n  postgres-connection-pool-size: " + what + "\n  postgres-connection-pool: " + what,
			"departs_from:\n  postgres-connection-pool-size: " + what + "\n  pg-connection-pool: " + what,
		},
		"new id already an entry": {
			"departs_from:\n  pg-connection-pool: " + what + "\n  postgres-connection-pool: " + what,
			"departs_from:\n  pg-connection-pool: " + what + "\n  postgres-connection-pool: " + what,
		},
		"not a mapping": {"departs_from: postgres-connection-pool", "departs_from: postgres-connection-pool"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, dir := newStore(t)
			rel := "knowledge/testing/pytest/pytest-fixture-teardown.md"
			// The fixture's own references to the note are not under test here.
			before := strings.ReplaceAll(read(t, dir, rel), "postgres-connection-pool", "deploy-flow")
			put := func(block string) string { return strings.Replace(before, "\nstatus:", "\n"+block+"\nstatus:", 1) }
			if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(rel)), []byte(put(c.in)), 0o600); err != nil {
				t.Fatal(err)
			}
			changed, err := s.Move("postgres-connection-pool", "pg-connection-pool")
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(changed, rel); got != (c.in != c.want) {
				t.Errorf("changed = %v, %s in it: %v", changed, rel, got)
			}
			if got := read(t, dir, rel); got != put(c.want) {
				t.Errorf("want:\n%s\ngot:\n%s", put(c.want), got)
			}
		})
	}
}
