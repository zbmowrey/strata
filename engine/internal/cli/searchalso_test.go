package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestSearchAlso(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	ids := func(args ...string) ([]string, []string, string) {
		t.Helper()
		out, errOut, code := run(t, append([]string{"--root", dir, "--format", "json", "search"}, args...)...)
		if code != 0 {
			t.Fatalf("%v: code=%d err=%q", args, code, errOut)
		}
		var r struct {
			Results []struct {
				ID  string `json:"id"`
				Via string `json:"via"`
			} `json:"results"`
			Also []string `json:"also"`
		}
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}
		var got, via []string
		for _, h := range r.Results {
			got = append(got, h.ID)
			via = append(via, h.Via)
		}
		return got, via, strings.Join(r.Also, "|")
	}
	one, _, _ := ids("jwt", "--limit", "3")
	two, _, _ := ids("alert", "--limit", "3")
	if len(one) == 0 || len(two) == 0 {
		t.Fatalf("fixture has no hits: %v %v", one, two)
	}
	merged, via, also := ids("jwt", "--also", "alert", "--limit", "3")
	if merged[0] != one[0] || via[0] != "jwt" || also != "alert" {
		t.Fatalf("merged=%v via=%v also=%q", merged, via, also)
	}
	if len(merged) > 3 {
		t.Fatalf("limit not applied: %v", merged)
	}
	found := false
	for i, id := range merged {
		if id == two[0] && via[i] == "alert" {
			found = true
		}
	}
	if !found && two[0] != one[0] {
		t.Fatalf("--also hit missing: merged=%v two=%v", merged, two)
	}
	// Inline filters of the first query apply to every wording.
	filtered, _, _ := ids("jwt kind:script", "--also", "alert")
	if len(filtered) != 0 {
		for _, id := range filtered {
			if id == two[0] {
				t.Fatalf("filter not inherited: %v", filtered)
			}
		}
	}
	out, _, code := run(t, "--root", dir, "search", "jwt", "--also", "alert", "--explain")
	if code != 0 || !strings.Contains(out, "via \"") {
		t.Fatalf("explain: %d %q", code, out)
	}
	for _, args := range [][]string{
		{"jwt", "--also", "kind:script"},
		{"jwt", "--also", "a", "--also", "b", "--also", "c", "--also", "d", "--also", "e"},
	} {
		if _, _, code := run(t, append([]string{"--root", dir, "search"}, args...)...); code != fail.Usage {
			t.Fatalf("%v: code=%d", args, code)
		}
	}
}
