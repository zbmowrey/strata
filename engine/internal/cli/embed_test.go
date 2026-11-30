package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// denseInstance is a copy of instance-basic with search.dense = "auto".
func denseInstance(t *testing.T) string {
	t.Helper()
	dir := testutil.CopyFixture(t, "instance-basic")
	p := filepath.Join(dir, ".strata", "config.toml")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(raw, []byte("\n[search]\ndense = \"auto\"\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestEmbedStatusWithoutModel(t *testing.T) {
	t.Parallel()
	out, _, code := run(t, "--root", fixtureRoot, "--format", "json", "embed", "status")
	var st struct {
		Model     string `json:"model"`
		Dir       string `json:"dir"`
		Dense     string `json:"dense"`
		Missing   []string
		V         int  `json:"v"`
		Installed bool `json:"installed"`
		Instance  bool `json:"instance"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &st) != nil {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if st.V != 1 || st.Installed || st.Model != "bge-small-en-v1.5" || !st.Instance || st.Dense != "auto" || len(st.Missing) != 4 {
		t.Fatalf("%+v", st)
	}
	out, _, code = run(t, "--root", fixtureRoot, "embed", "status")
	if code != 0 || !strings.Contains(out, "not installed (strata embed install)") || !strings.Contains(out, "vectors    0 of") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestEmbedInstallRemoveErrors(t *testing.T) {
	t.Parallel()
	_, errOut, code := run(t, "embed", "remove")
	if code != 0 || !strings.Contains(errOut, "no model installed") {
		t.Fatalf("remove: code=%d stderr=%q", code, errOut)
	}
	_, errOut, code = run(t, "embed", "install", "--from", t.TempDir())
	if code != fail.Runtime || !strings.Contains(errOut, "model.safetensors") || !strings.Contains(errOut, "re-run `strata embed install`") {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	_, errOut, code = run(t, "--root", fixtureRoot, "embed", "index")
	if code != fail.Runtime || !strings.Contains(errOut, "strata embed install") {
		t.Fatalf("index: code=%d stderr=%q", code, errOut)
	}
}

func TestSearchDenseAutoWithoutModel(t *testing.T) {
	t.Parallel()
	dir := denseInstance(t)
	out, errOut, code := run(t, "--root", dir, "search", "rollback")
	if code != 0 || !strings.Contains(out, "rollback-procedure") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if errOut != "" { // the default is "auto": no model means lexical search, silently
		t.Fatalf("advisory without a model: %q", errOut)
	}
	if _, errOut, _ = run(t, "--root", dir, "-q", "search", "rollback"); errOut != "" {
		t.Fatalf("--quiet: %q", errOut)
	}
}

// withFakeModel swaps the model loader for a deterministic embedder.
func withFakeModel(t *testing.T) {
	t.Helper()
	fake := &testutil.FakeEmbedder{Model: embed.VectorModelID} // what a loaded model stores
	prev, prevPresent := openDenseModel, modelPresent
	openDenseModel = func() (denseModel, error) { return fake, nil }
	modelPresent = func() bool { return true }
	t.Cleanup(func() { openDenseModel, modelPresent = prev, prevPresent })
}

func TestSearchDenseFused(t *testing.T) { //nolint:paralleltest // replaces the package-level model loader
	withFakeModel(t)
	dir := denseInstance(t)
	_, errOut, code := run(t, "--root", dir, "--no-refresh", "search", "undo previous")
	if code != 0 || !strings.Contains(errOut, "no vectors yet") {
		t.Fatalf("before indexing: code=%d stderr=%q", code, errOut)
	}
	out, errOut, code := run(t, "--root", dir, "search", "undo previous", "--explain")
	if code != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(errOut, "embedding 42 documents for dense search") {
		t.Fatalf("backfill notice: %q", errOut)
	}
	if !strings.HasPrefix(out, "dense: gate=relaxed (no lexical hit matched every query term) → RRF k=5, lexical 1 : dense 5") ||
		!strings.Contains(out, "rollback-procedure") || !strings.Contains(out, "dense rank 1 cosine=") {
		t.Fatalf("explain: %q", out)
	}
	out, _, code = run(t, "--root", dir, "--format", "json", "search", "rollback procedure")
	var res struct {
		Dense struct {
			Gate string `json:"gate"`
		} `json:"dense"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || res.Dense.Gate != "strict" {
		t.Fatalf("json: %q", out)
	}
	out, _, code = run(t, "--root", dir, "embed", "index")
	if code != 0 || !strings.HasPrefix(out, "embedded 0 documents") || !strings.Contains(out, "42 of 42 have vectors") {
		t.Fatalf("embed index: code=%d out=%q", code, out)
	}
	out, _, code = run(t, "--root", dir, "--format", "json", "embed", "index")
	if code != 0 || !strings.Contains(out, `"vectors":42`) {
		t.Fatalf("embed index json: %q", out)
	}
	out, _, code = run(t, "--root", dir, "embed", "status")
	if code != 0 || !strings.Contains(out, "vectors    42 of 42") || !strings.Contains(out, `search.dense = "auto"`) {
		t.Fatalf("status: %q", out)
	}
}

func TestSearchDenseDefersLargeFirstIndex(t *testing.T) { //nolint:paralleltest // replaces package-level loader and limit
	withFakeModel(t)
	prev := denseInlineMax
	denseInlineMax = 10 // the fixture has 42 documents without vectors
	t.Cleanup(func() { denseInlineMax = prev })
	dir := denseInstance(t)
	out, errOut, code := run(t, "--root", dir, "--format", "json", "search", "rollback")
	if code != 0 || !strings.Contains(errOut, "42 documents need vectors") || !strings.Contains(errOut, "strata embed index") {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	if strings.Contains(out, `"dense"`) {
		t.Fatalf("dense ran despite the deferred index: %q", out)
	}
	out, _, code = run(t, "--root", dir, "embed", "index")
	if code != 0 || !strings.Contains(out, "42 of 42 have vectors") {
		t.Fatalf("embed index: %q", out)
	}
}
