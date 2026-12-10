package garden

import (
	"context"
	"testing"
)

func TestFlagsOpenResolvedAndGone(t *testing.T) {
	t.Parallel()
	inst := seeded(t)
	tel(t, inst.Root, "2026-10",
		ev("2026-06-01", "old", "flag", `"id":"oauth-scopes-glossary","kind":"stale","why":"outside the window"`),
		ev("2026-10-02", "a", "flag", `"id":"no-such-shard","kind":"unclear","why":"gone"`),
		ev("2026-10-03", "a", "flag", `"id":"auth-token-storage","kind":"contradicts","why":"first"`),
		ev("2026-10-04", "b", "flag", `"id":"auth-token-storage","kind":"resolved","why":"fixed"`),
		ev("2026-10-05", "c", "flag", `"id":"auth-token-storage","kind":"unclear","why":"flagged again after the fix"`))
	p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Task{}
	for _, task := range p.Tasks {
		if task.Type == ReviewFlag {
			got[task.Targets[0]] = task
		}
	}
	if len(got) != 2 {
		t.Fatalf("review-flag tasks: %v", got)
	}
	again, ok := got["auth-token-storage"]
	if !ok || again.Evidence["flags"] != 1 || again.Evidence["last"] != "2026-10-05" {
		t.Errorf("a flag after a resolve reopens with only the later flags: %+v", again.Evidence)
	}
	if _, ok := got["jwt-clock-skew"]; !ok {
		t.Errorf("the seeded open flag is missing: %v", got)
	}
}
