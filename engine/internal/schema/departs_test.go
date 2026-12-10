package schema

import (
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/doc"
)

// withDeparts is the good shard with a departs_from block in its frontmatter.
func withDeparts(block string) string {
	return strings.Replace(good, "occurrences: 2\n", "occurrences: 2\n"+block+"\n", 1)
}

func TestDepartsFromValid(t *testing.T) {
	t.Parallel()
	k := config.Default().Knowledge
	src := withDeparts("departs_from:\n  webhooks-principle: {reason: contract, what: \"no outbox, retries or signatures\"}\n  error-handling: {reason: contract, what: handlers return String messages}")
	if got := shard(t, src, "d/t/good-shard.md", k, false); len(got) != 0 {
		t.Fatalf("valid departs_from: %v", got)
	}
	k.DepartureReasons = []string{"contract", "legacy"}
	if got := shard(t, src, "d/t/good-shard.md", k, false); len(got) != 0 {
		t.Fatalf("reason in vocabulary: %v", got)
	}
	if got := shard(t, withDeparts("departs_from: null"), "d/t/good-shard.md", k, false); len(got) != 0 {
		t.Fatalf("null departs_from: %v", got)
	}
}

func TestDepartsFromRules(t *testing.T) {
	t.Parallel()
	k := config.Default().Knowledge
	long := strings.Repeat("x", MaxDepartureWhat+1)
	cases := map[string]struct{ block, rule string }{
		"not a mapping":     {"departs_from: [a-b]", RuleDepartsShape},
		"scalar":            {"departs_from: a-b", RuleDepartsShape},
		"value not map":     {"departs_from: {a-b: contract}", RuleDepartsShape},
		"extra key":         {"departs_from: {a-b: {reason: contract, what: x, why: y}}", RuleDepartsShape},
		"list reason":       {"departs_from: {a-b: {reason: [a], what: x}}", RuleDepartsShape},
		"missing reason":    {"departs_from: {a-b: {what: x}}", RuleDepartsReason},
		"empty reason":      {"departs_from: {a-b: {reason: \"\", what: x}}", RuleDepartsReason},
		"missing what":      {"departs_from: {a-b: {reason: contract}}", RuleDepartsWhat},
		"empty what":        {"departs_from: {a-b: {reason: contract, what: \" \"}}", RuleDepartsWhat},
		"long what":         {"departs_from: {a-b: {reason: contract, what: " + long + "}}", RuleDepartsWhat},
		"multi-line what":   {"departs_from:\n  a-b:\n    reason: contract\n    what: |\n      one\n      two", RuleDepartsWhat},
		"departs from self": {"departs_from: {good-shard: {reason: contract, what: x}}", RuleDepartsSelf},
	}
	for name, tc := range cases {
		got := shard(t, withDeparts(tc.block), "d/t/good-shard.md", k, false)
		if !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("%s: got %v, want [%s]", name, got, tc.rule)
		}
	}
	k.DepartureReasons = []string{"contract"}
	if got := shard(t, withDeparts("departs_from: {a-b: {reason: whim, what: x}}"), "d/t/good-shard.md", k, false); !slices.Equal(got, []string{RuleDepartsReason}) {
		t.Errorf("reason outside vocabulary: %v", got)
	}
}

func TestDepartures(t *testing.T) {
	t.Parallel()
	d, err := doc.Parse("x.md", []byte("---\ndeparts_from:\n  zz-b: {reason: contract, what: second}\n  aa-a: {reason: legacy, what: first}\n  bad: text\n---\nbody\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := Departures(d.Meta)
	want := []Departure{{Target: "aa-a", Reason: "legacy", What: "first"}, {Target: "zz-b", Reason: "contract", What: "second"}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
	if len(Departures(&doc.Meta{})) != 0 {
		t.Fatal("no departs_from")
	}
}
