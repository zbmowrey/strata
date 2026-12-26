package cli

import (
	"regexp"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

var reMS = regexp.MustCompile(`"ms": ?[0-9.]+`)

func TestFormatOneIsUnchanged(t *testing.T) {
	t.Parallel()
	plain, one := testutil.CopyFixture(t, "instance-basic"), formatFixture(t, "1\n")
	for _, args := range []string{"search postgres --format json", "show ci-flake", "lint", "map", "doctor --format json"} {
		outs := make([]string, 0, 2)
		for _, root := range []string{plain, one} {
			stdout, _, code := run(t, append([]string{"--root", root}, strings.Fields(args)...)...)
			if code == fail.Format {
				t.Errorf("strata %s: refused", args)
			}
			outs = append(outs, reMS.ReplaceAllString(strings.ReplaceAll(stdout, root, "ROOT"), ""))
		}
		if outs[0] != outs[1] {
			t.Errorf("strata %s differs:\n%s\n%s", args, outs[0], outs[1])
		}
	}
	for _, args := range []string{"capture a-new-fact", "hubs", "telemetry prune"} {
		if _, stderr, code := run(t, append([]string{"--root", one}, strings.Fields(args)...)...); code != fail.OK {
			t.Errorf("strata %s: exit %d: %s", args, code, stderr)
		}
	}
}
