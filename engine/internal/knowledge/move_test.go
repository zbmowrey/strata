package knowledge

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A renamed shard keeps every reviewed-pair record that names it, in each
// list form an author may write.
func TestMoveRewritesReviewedPairs(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"distinct_from", "compatible_with", "link_declined"} {
		for form, c := range map[string]struct{ in, want string }{
			"inline": {key + ": [deploy-flow, postgres-connection-pool]", key + ": [deploy-flow, pg-connection-pool]"},
			"block":  {key + ":\n  - postgres-connection-pool\n  - deploy-flow", key + ": [pg-connection-pool, deploy-flow]"},
			"scalar": {key + ": postgres-connection-pool", key + ": pg-connection-pool"},
			"twice":  {key + ": [postgres-connection-pool, postgres-connection-pool]", key + ": [pg-connection-pool, pg-connection-pool]"},
		} {
			t.Run(key+"/"+form, func(t *testing.T) {
				t.Parallel()
				s, dir := newStore(t)
				rel := "knowledge/testing/pytest/pytest-fixture-teardown.md"
				raw := strings.Replace(read(t, dir, rel), "\nstatus:", "\n"+c.in+"\nstatus:", 1)
				if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(rel)), []byte(raw), 0o600); err != nil {
					t.Fatal(err)
				}
				changed, err := s.Move("postgres-connection-pool", "pg-connection-pool")
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Contains(changed, rel) {
					t.Errorf("changed = %v, want %s in it", changed, rel)
				}
				if got := read(t, dir, rel); !strings.Contains(got, "\n"+c.want+"\nstatus:") || strings.Contains(got, "postgres-connection-pool") {
					t.Errorf("want %q in:\n%s", c.want, got)
				}
			})
		}
	}
}
