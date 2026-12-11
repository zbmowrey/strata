package garden

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// bashEvents returns n bash events of one command spread over the given
// number of sessions and days (2026-11-01 onwards).
func bashEvents(token, hash string, n, sessions, days, length int) []string {
	out := make([]string, 0, n)
	for i := range n {
		out = append(out, ev(fmt.Sprintf("2026-11-%02d", 1+i%days), fmt.Sprintf("%s-s%d", hash, i%sessions), "bash",
			fmt.Sprintf(`"first_token":%q,"normalized_hash":%q,"length":%d`, token, hash, length)))
	}
	return out
}

func scriptifyTasks(t *testing.T, inst *config.Instance) []Task {
	t.Helper()
	p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
	if err != nil {
		t.Fatal(err)
	}
	var out []Task
	for _, x := range p.Tasks {
		if x.Type == Scriptify {
			out = append(out, x)
		}
	}
	return out
}

func scriptifyInstance(t *testing.T, events ...[]string) *config.Instance {
	t.Helper()
	root := testutil.CopyFixture(t, "instance-basic")
	tel(t, root, "2026-11", slices.Concat(events...)...)
	inst, err := config.Open(root, "")
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

func TestScriptifyBarSkipAndRank(t *testing.T) {
	t.Parallel()
	inst := scriptifyInstance(t,
		bashEvents("kubectl", "aaaa000000000001", 12, 3, 3, 60),  // passes: rank 36
		bashEvents("ssh", "aaaa000000000002", 30, 5, 4, 80),      // passes: rank 150
		bashEvents("curl", "aaaa000000000003", 9, 3, 3, 60),      // too few repeats
		bashEvents("curl", "aaaa000000000004", 40, 2, 3, 60),     // too few sessions
		bashEvents("curl", "aaaa000000000005", 40, 4, 2, 60),     // too few days
		bashEvents("tea", "aaaa000000000006", 40, 4, 4, 8),       // trivially short
		bashEvents("cd", "aaaa000000000007", 400, 9, 5, 90),      // navigation: skipped
		bashEvents("git", "aaaa000000000008", 400, 9, 5, 90),     // skipped by default
		bashEvents("strata", "aaaa000000000009", 400, 9, 5, 90),  // already a script runner
		bashEvents("python3", "aaaa00000000000a", 400, 9, 5, 90), // script runner
	)
	got := scriptifyTasks(t, inst)
	if len(got) != 2 || got[0].ID != "scriptify:bash:aaaa000000000002" || got[1].ID != "scriptify:bash:aaaa000000000001" {
		t.Fatalf("tasks (want ssh then kubectl): %+v", got)
	}
	if got[0].Rank != 150 || got[0].Evidence["days"] != 4 || got[0].Evidence["typical_length"] != 80 || got[0].Evidence["first_token"] != "ssh" {
		t.Errorf("evidence: %+v", got[0])
	}
	if a := got[0].SuggestedAction; !strings.Contains(a, "keeps no command text") || !strings.Contains(a, "strata garden dismiss scriptify:bash:aaaa000000000002") {
		t.Errorf("action: %q", a)
	}
	// The skip list is configuration: with git allowed it outranks the rest,
	// and `strata` stays out whatever the list says.
	inst.Config.Garden.Scriptify.Skip = []string{"cd"}
	got = scriptifyTasks(t, inst)
	if len(got) != 4 || got[0].Evidence["first_token"] != "git" && got[0].Evidence["first_token"] != "python3" {
		t.Fatalf("custom skip list: %+v", got)
	}
	for _, x := range got {
		if x.Evidence["first_token"] == "strata" || x.Evidence["first_token"] == "cd" {
			t.Errorf("skipped program planned: %+v", x)
		}
	}
}

func TestScriptifyCapAndDismissal(t *testing.T) {
	t.Parallel()
	var events [][]string
	for i := range 8 {
		events = append(events, bashEvents("kubectl", fmt.Sprintf("bbbb00000000000%d", i), 10+i, 3, 3, 60))
	}
	inst := scriptifyInstance(t, events...)
	got := scriptifyTasks(t, inst)
	if len(got) != 5 || got[0].ID != "scriptify:bash:bbbb000000000007" || got[4].ID != "scriptify:bash:bbbb000000000003" {
		t.Fatalf("cap 5, highest sessions x repeats first: %+v", got)
	}
	// A dismissed candidate never returns; the next one takes its place.
	if err := Dismiss(inst, got[0].ID, "one-off incident", today); err != nil {
		t.Fatal(err)
	}
	got = scriptifyTasks(t, inst)
	if len(got) != 5 || got[0].ID != "scriptify:bash:bbbb000000000006" || got[4].ID != "scriptify:bash:bbbb000000000002" {
		t.Fatalf("after dismissal: %+v", got)
	}
	d, err := Dismissed(inst)
	if err != nil || !d["scriptify:bash:bbbb000000000007"] || len(d) != 1 {
		t.Fatalf("dismissed: %v %v", d, err)
	}
	inst.Config.Garden.Scriptify.MaxTasks = 1
	if got = scriptifyTasks(t, inst); len(got) != 1 {
		t.Fatalf("max_tasks 1: %+v", got)
	}
	inst.Config.Garden.Scriptify.MaxTasks = 0
	if got = scriptifyTasks(t, inst); len(got) != 0 {
		t.Fatalf("max_tasks 0: %+v", got)
	}
	// Only usage-pattern tasks can be dismissed.
	for _, id := range []string{"reverify-drift:some-shard", "scriptify", "nonsense"} {
		if err := Dismiss(inst, id, "", today); fail.CodeOf(err) != fail.Usage {
			t.Errorf("Dismiss(%q) = %v, want a usage error", id, err)
		}
	}
	// A malformed line is skipped, not fatal.
	testutil.WriteFile(t, inst.Root, DismissedFile, "not json\n{\"id\":\"scriptify:bash:x\",\"at\":\"2026-11-07T00:00:00Z\"}\n")
	if d, err := Dismissed(inst); err != nil || len(d) != 1 || !d["scriptify:bash:x"] {
		t.Fatalf("malformed line: %v %v", d, err)
	}
}
