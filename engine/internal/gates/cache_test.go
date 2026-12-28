package gates

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/finding"
)

// Freeze the old key for this file-scope gate with an absolute tool path.
// Its cache stored findings even when a signal interrupted the tool.
func legacyModuleKey(t *testing.T, root string, g Gate) string {
	t.Helper()
	g.Workdir, g.Module = "a", ""
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(g.Cmd[0])
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	writeField(h, "gate", string(raw))
	writeField(h, "argv", fmt.Sprint(g.Cmd))
	writeField(h, "tool", fmt.Sprintf("%s %d %d", g.Cmd[0], fi.Size(), fi.ModTime().UnixNano()))
	hashFile(h, root, "a/a.go")
	return g.ID + "-" + hex.EncodeToString(h.Sum(nil))[:32]
}

func TestCacheSkipsLegacyInterruptedModule(t *testing.T) {
	t.Parallel()
	inst, root := repo(t, map[string]string{
		"a/go.mod": "module a\n", "a/a.go": "package a\n",
		"b/go.mod": "module b\n", "b/b.go": "package b\n",
	})
	counter := filepath.Join(t.TempDir(), "runs")
	bin := tool(t, "lint", `
if [ "${PWD##*/}" = a ]; then
    if [ ! -f "`+counter+`" ]; then
        echo run >> "`+counter+`"
        echo 'a.go:1: info: partial'
        kill -9 $$
    fi
    echo run >> "`+counter+`"
else
    echo 'b.go:1: info: advice'
fi`)
	cfg := cfgOf(t, `
[[gate]]
id = "lint"
module = "go.mod"
cmd = ["`+bin+`"]
parser = "lines"
severity = "info"
`)
	r := Runner{Inst: inst, Cfg: cfg}
	key := legacyModuleKey(t, root, cfg.Gates[0])
	r.cachePut(key, []finding.Finding{{File: "a.go", Severity: finding.Info, Message: "old partial"}})
	run := func() GateResult {
		t.Helper()
		rep, err := r.Run(t.Context(), Request{Stage: StageStop, Files: []string{"a/a.go", "b/b.go"}})
		if err != nil {
			t.Fatal(err)
		}
		return rep.Gates[0]
	}
	g := run()
	if runs(t, counter) != 1 || g.Status != StatusFail || !g.ToolFailed || g.Blocking != 0 ||
		len(g.Findings) != 2 || g.Findings[0].Message != "partial" || g.Findings[1].Message != "advice" {
		t.Fatalf("expected fresh signal failure and advice, runs=%d, got %+v", runs(t, counter), g)
	}
	for _, want := range []string{StatusFail, StatusCached} {
		g = run()
		if runs(t, counter) != 2 || g.Status != want || g.ToolFailed || len(g.Findings) != 1 || g.Findings[0].Message != "advice" {
			t.Fatalf("expected healthy module and advice (%s), runs=%d, got %+v", want, runs(t, counter), g)
		}
	}
	if old, ok := r.cacheGet(key, 0); !ok || len(old) != 1 || old[0].Message != "old partial" {
		t.Fatal("legacy entry was changed or removed")
	}
}
