package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// An id longer than the 40-rune column must print whole: readers copy it into show.
func TestSearchLinesKeepLongIDs(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	id := "nas-issue-adm-firewall-ignores-docker-host-ip-binding"
	shard := "---\nid: " + id + "\ntitle: ADM firewall ignores a docker host-ip binding\n" +
		"summary: The zanzibar firewall does not filter a port published on a host IP.\ntype: gotcha\n" +
		"tags: [nas]\nstatus: active\ntrust: observed\ncreated: 2026-06-01\nupdated: 2026-10-01\n" +
		"sources:\n  - { kind: session, ref: \"x\", at: 2026-06-01 }\n---\nThe zanzibar firewall ignores it.\n"
	path := filepath.Join(dir, "knowledge", "infra", "nas", id+".md")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(shard), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := run(t, "--root", dir, "search", "zanzibar firewall")
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	if !strings.Contains(out, id+"  ") {
		t.Fatalf("long id cut in listing:\n%s", out)
	}
}
