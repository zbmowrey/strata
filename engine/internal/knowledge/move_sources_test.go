package knowledge

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A renamed shard's path is rewritten where a source's ref is exactly that
// path; the rest of the entry, and any longer ref, stays as written.
func TestMoveRewritesSourcePaths(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	src, err := s.findShard("postgres-connection-pool")
	if err != nil {
		t.Fatal(err)
	}
	oldRel := src.Rel
	newRel := strings.Replace(oldRel, "postgres-connection-pool", "pg-connection-pool", 1)
	const tail = ", at: 2026-10-01, hash: \"xxh3:0123456789abcdef\"}"
	for name, c := range map[string]struct{ in, want string }{
		"flow":          {"  - {kind: file, ref: OLD" + tail + " # why", "  - {kind: file, ref: NEW" + tail + " # why"},
		"double quoted": {"  - {kind: file, ref: \"OLD\"" + tail, "  - {kind: file, ref: \"NEW\"" + tail},
		"block":         {"  - kind: file\n    ref: 'OLD' # OLD\n    at: 2026-10-01", "  - kind: file\n    ref: 'NEW' # OLD\n    at: 2026-10-01"},
		"twice": {
			"  - {kind: file, ref: OLD}\n  - {kind: file, ref: docs/a.md}\n  - {kind: file, ref: OLD}",
			"  - {kind: file, ref: NEW}\n  - {kind: file, ref: docs/a.md}\n  - {kind: file, ref: NEW}",
		},
		"named in a comment and a longer ref first": {
			"  # OLD\n  - {kind: file, ref: \"OLD:12\"}\n  - {kind: file, ref: OLD}",
			"  # OLD\n  - {kind: file, ref: \"OLD:12\"}\n  - {kind: file, ref: NEW}",
		},
		"not exactly the path": {
			"  - {kind: file, ref: \"OLD (map shape)\"}\n  - {kind: file, ref: \"OLD#pool\"}\n  - {kind: file, ref: other/OLD}",
			"  - {kind: file, ref: \"OLD (map shape)\"}\n  - {kind: file, ref: \"OLD#pool\"}\n  - {kind: file, ref: other/OLD}",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, dir := newStore(t)
			rel := "knowledge/testing/pytest/pytest-fixture-teardown.md"
			paths := strings.NewReplacer("OLD", oldRel, "NEW", newRel)
			// The fixture's own sources and references are not under test here.
			fixture := strings.ReplaceAll(read(t, dir, rel), "postgres-connection-pool", "deploy-flow")
			before, err := SetKey([]byte(fixture), "sources", "[]")
			if err != nil {
				t.Fatal(err)
			}
			put := func(items string) string {
				return strings.Replace(string(before), "sources: []", "sources:\n"+paths.Replace(items), 1)
			}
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
