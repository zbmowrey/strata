package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/index"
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
	if !strings.HasPrefix(out, "dense: gate=relaxed (no lexical hit matched every query term) → RRF k=5, lexical 1 : dense 1") ||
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

// withInline sets how many vectors one search may add.
func withInline(t *testing.T, lim index.VectorLimit) {
	t.Helper()
	prev := denseInline
	denseInline = lim
	t.Cleanup(func() { denseInline = prev })
}

// A first index fills over several searches. Until three quarters of the
// documents have vectors the results are lexical only; every search that
// leaves some missing says so.
func TestSearchDenseFillsInSteps(t *testing.T) { //nolint:paralleltest // replaces package-level loader and limit
	withFakeModel(t)
	withInline(t, index.VectorLimit{Max: 10}) // the fixture has 42 documents without vectors
	dir := denseInstance(t)
	for i, want := range []struct {
		warning string
		dense   bool
	}{
		{"32 of 42 still need one; results are lexical only", false},
		{"22 of 42 still need one", false},
		{"12 of 42 still need one", false},
		{"dense search is incomplete: 2 of 42 documents", true},
		{"", true},
		{"", true},
	} {
		out, errOut, code := run(t, "--root", dir, "--format", "json", "search", "rollback")
		if code != 0 || strings.Contains(out, `"dense"`) != want.dense {
			t.Fatalf("search %d: code=%d dense want %v: %q %q", i+1, code, want.dense, out, errOut)
		}
		if want.warning == "" {
			if strings.Contains(errOut, "warning:") {
				t.Fatalf("search %d warned: %q", i+1, errOut)
			}
			continue
		}
		if !strings.Contains(errOut, want.warning) || !strings.Contains(errOut, "strata embed index") {
			t.Fatalf("search %d: %q", i+1, errOut)
		}
	}
}

// changedNotes returns an instance with every vector stored and then n notes
// changed, as after the merge of a large branch.
func changedNotes(t *testing.T, n int) string {
	t.Helper()
	dir := denseInstance(t)
	note := func(i int, body string) {
		testutil.WriteFile(t, dir, fmt.Sprintf("knowledge/testing/bulk/bulk-note-%04d.md", i),
			fmt.Sprintf("---\nid: bulk-note-%04d\ntitle: \"Bulk note %d\"\nsummary: \"Bulk note %d.\"\ntype: fact\nstatus: active\ntrust: observed\ncreated: 2026-11-01\nupdated: 2026-11-01\n---\n%s\n", i, i, i, body))
	}
	for i := range 1300 {
		note(i, "Before the merge.")
	}
	if _, errOut, code := run(t, "--root", dir, "embed", "index"); code != 0 {
		t.Fatalf("embed index: %q", errOut)
	}
	for i := range n {
		note(i, "Changed by the merge.")
	}
	return dir
}

func vectorsLine(t *testing.T, dir string) string {
	t.Helper()
	out, _, _ := run(t, "--root", dir, "embed", "status")
	_, line, _ := strings.Cut(out, "vectors    ")
	return line
}

// The case of 2026-12-25 (know ERG-2526): 315 changed notes switched search
// by meaning off until someone ran `strata embed index`.
func TestSearchHealsAfterLargeMerge(t *testing.T) { //nolint:paralleltest // replaces the package-level model loader
	withFakeModel(t)
	withInline(t, index.VectorLimit{Max: denseInline.Max}) // no time limit: the count must not depend on the machine
	dir := changedNotes(t, 315)
	search := func() (out, errOut string) {
		out, errOut, code := run(t, "--root", dir, "--format", "json", "search", "undo previous")
		if code != 0 || !strings.Contains(out, `"dense"`) {
			t.Fatalf("search: %d %q %q", code, out, errOut)
		}
		return out, errOut
	}
	if _, errOut := search(); !strings.Contains(errOut, "incomplete: 115 of 1342 documents") {
		t.Fatalf("first search: %q", errOut)
	}
	for i := range 2 {
		if _, errOut := search(); strings.Contains(errOut, "warning:") {
			t.Fatalf("search %d after the first warned: %q", i+1, errOut)
		}
		if line := vectorsLine(t, dir); !strings.HasPrefix(line, "1342 of 1342") {
			t.Fatalf("not healed: %q", line)
		}
	}
}

// Searches at the same time share the work: one embeds, the others answer
// from what is there and say what is missing.
func TestSearchesHealTogether(t *testing.T) { //nolint:paralleltest // replaces the package-level model loader
	withFakeModel(t)
	withInline(t, index.VectorLimit{Max: denseInline.Max})
	dir := changedNotes(t, 315)
	for range 3 {
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				if out, errOut, code := run(t, "--root", dir, "--format", "json", "search", "undo previous"); code != 0 || !strings.Contains(out, "rollback-procedure") {
					t.Errorf("search: %d %q %q", code, out, errOut)
				}
			})
		}
		wg.Wait()
	}
	if line := vectorsLine(t, dir); !strings.HasPrefix(line, "1342 of 1342") {
		t.Fatalf("not healed: %q", line)
	}
}
