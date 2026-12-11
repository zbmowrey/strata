package garden

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// planeVec is a unit vector at angle (radians) in plane k: vectors in
// different planes are orthogonal, vectors in one plane have cosine
// cos(angle difference).
func planeVec(k int, angle float64) []float32 {
	v := make([]float32, 12)
	v[2*k], v[2*k+1] = float32(math.Cos(angle)), float32(math.Sin(angle))
	return v
}

// storeVectors refreshes the instance's index and stores the given
// embeddings as the dense model's vectors.
func storeVectors(t *testing.T, inst *config.Instance, vecs map[string][]float32) {
	t.Helper()
	ctx := context.Background()
	ix, _, err := index.Open(ctx, inst, index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	for id, v := range vecs {
		res, err := ix.DB().ExecContext(ctx, "INSERT OR REPLACE INTO vectors(doc, model, dim, vec) SELECT rowid, ?, ?, ? FROM docs WHERE id = ?", embed.VectorModelID, len(v), index.EncodeVector(v), id)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			t.Fatalf("no indexed document %q", id)
		}
	}
}

func dupTasks(t *testing.T, inst *config.Instance) (*Plan, []Task) {
	t.Helper()
	p, err := Run(context.Background(), inst, Options{Now: now, Plan: true})
	if err != nil {
		t.Fatal(err)
	}
	var out []Task
	for _, x := range p.Tasks {
		if x.Type == MergeDuplicates {
			out = append(out, x)
		}
	}
	return p, out
}

// denseSeeded is the seeded instance (one lexical duplicate pair) with
// stored embeddings that put four more pairs within the threshold.
func denseSeeded(t *testing.T) *config.Instance {
	t.Helper()
	inst := seeded(t)
	testutil.WriteFile(t, inst.Root, "knowledge/api/http/retry-budget-on.md", shard("retry-budget-on", "Clients retry with a budget", "fact", "2026-10-01", "", "Clients retry idempotent calls with a budget. See [[retry-budget-off]]."))
	testutil.WriteFile(t, inst.Root, "knowledge/api/http/retry-budget-off.md", shard("retry-budget-off", "Clients never retry writes", "fact", "2026-10-01", "", "Writes are not retried. See [[retry-budget-on]]."))
	testutil.WriteFile(t, inst.Root, "knowledge/api/http/reviewed-a.md", shard("reviewed-a", "Gateway buffering limits", "fact", "2026-10-01", "distinct_from: [reviewed-b]\n", "The gateway buffers bodies. See [[reviewed-b]]."))
	testutil.WriteFile(t, inst.Root, "knowledge/api/http/reviewed-b.md", shard("reviewed-b", "Proxy body size ceiling", "fact", "2026-10-01", "", "The proxy caps bodies. See [[reviewed-a]]."))
	storeVectors(t, inst, map[string][]float32{
		"api-error-format": planeVec(0, 0), "request-id-propagation": planeVec(0, 0.1), // cosine 0.995
		"pagination-cursor": planeVec(1, 0), "rate-limit-headers": planeVec(1, 0.3), // 0.955
		"image-tagging": planeVec(2, 0), "deploy-freeze-window": planeVec(2, 0.2), // 0.980, one side user-stated
		"ci-pipeline-stages": planeVec(3, 0), "deploy-flow": planeVec(3, 0.6), // 0.825: below the default
		"retry-budget-on": planeVec(4, 0), "retry-budget-off": planeVec(4, 0.05), // negated twin
		"reviewed-a": planeVec(5, 0), "reviewed-b": planeVec(5, 0.05), // distinct_from
		"pg-connection-pool-size": planeVec(0, 1.5), "postgres-connection-pool": planeVec(0, 1.55), // the lexical pair
	})
	return inst
}

func TestDenseDuplicateTasks(t *testing.T) {
	t.Parallel()
	inst := denseSeeded(t)
	p, got := dupTasks(t, inst)
	var ids []string
	for _, x := range got {
		ids = append(ids, x.ID)
	}
	want := []string{
		"merge-duplicates:pg-connection-pool-size+postgres-connection-pool", // lexical first
		"merge-duplicates:api-error-format+request-id-propagation",          // then dense by cosine
		"merge-duplicates:deploy-freeze-window+image-tagging",
		"merge-duplicates:pagination-cursor+rate-limit-headers",
	}
	if strings.Join(ids, " ") != strings.Join(want, " ") {
		t.Fatalf("tasks:\n got %v\nwant %v", ids, want)
	}
	if ev := got[0].Evidence; ev["signal"] != SignalBoth || ev["cosine"] != 1.0 || ev["title_dice"] == nil || !strings.HasPrefix(got[0].SuggestedAction, "merge into") {
		t.Errorf("lexical+dense task: %+v", got[0])
	}
	d := got[1]
	if d.Evidence["signal"] != SignalDense || d.Evidence["cosine"] != 1.0 || d.Evidence["linked"] != false || d.Risk != Low || d.Evidence["title_dice"] != nil {
		t.Errorf("dense task: %+v", d)
	}
	if d.SuggestedAction != "possible duplicate (embedding cosine 1.00): compare, then merge or declare distinct_from" {
		t.Errorf("dense wording: %q", d.SuggestedAction)
	}
	if got[2].Risk != Medium || got[2].Evidence["cosine"] != 0.98 {
		t.Errorf("user-stated side is medium risk: %+v", got[2])
	}
	if len(p.Warnings) != 0 {
		t.Errorf("warnings: %v", p.Warnings)
	}
	// The order survives the plan file.
	raw, err := os.ReadFile(inst.Path(PlanFile))
	if err != nil {
		t.Fatal(err)
	}
	var onDisk Plan
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatal(err)
	}
	onDisk.finish(nil)
	i := slices.IndexFunc(onDisk.Tasks, func(x Task) bool { return x.Type == MergeDuplicates })
	if i < 0 || onDisk.Tasks[i].ID != want[0] || onDisk.Tasks[i+1].ID != want[1] || onDisk.Tasks[i+1].Rank != d.Rank {
		t.Fatalf("plan file order: %+v", onDisk.Tasks[i:i+2])
	}
}

func TestDenseDuplicateThresholdAndCap(t *testing.T) {
	t.Parallel()
	inst := denseSeeded(t)
	// A lower threshold admits the 0.825 pair; the cap keeps the two closest.
	inst.Config.Dupes.DenseThreshold = 0.8
	if _, got := dupTasks(t, inst); len(got) != 5 || got[4].ID != "merge-duplicates:ci-pipeline-stages+deploy-flow" {
		t.Fatalf("threshold 0.8: %+v", got)
	}
	inst.Config.Dupes.MaxDenseTasks = 2
	p, got := dupTasks(t, inst)
	if len(got) != 3 || got[1].ID != "merge-duplicates:api-error-format+request-id-propagation" || got[2].ID != "merge-duplicates:deploy-freeze-window+image-tagging" {
		t.Fatalf("cap 2: %+v", got)
	}
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "4 dense candidates") || !strings.Contains(p.Warnings[0], "max_dense_tasks") {
		t.Errorf("cap warning: %v", p.Warnings)
	}
	// Off: by threshold 0, or with dense search off. Lexical rules remain.
	inst.Config.Dupes.DenseThreshold = 0
	if _, got := dupTasks(t, inst); len(got) != 1 || got[0].Evidence["signal"] != SignalLexical {
		t.Fatalf("threshold 0: %+v", got)
	}
	inst.Config.Dupes.DenseThreshold = 0.8
	inst.Config.Search.Dense = config.DenseOff
	if _, got := dupTasks(t, inst); len(got) != 1 {
		t.Fatalf("search.dense off: %+v", got)
	}
}

// TestDenseDuplicatesWithoutVectors: no stored vectors (no model was ever
// installed) leaves the lexical rules, silently.
func TestDenseDuplicatesWithoutVectors(t *testing.T) {
	t.Parallel()
	p, got := dupTasks(t, seeded(t))
	if len(got) != 1 || got[0].Evidence["signal"] != SignalLexical || got[0].Evidence["cosine"] != nil || len(p.Warnings) != 0 {
		t.Fatalf("lexical only: %+v %v", got, p.Warnings)
	}
}

// TestDenseDuplicatesInGardenWorktree: a garden worktree's index is new and
// holds no vectors, so the plan reads the main instance's.
func TestDenseDuplicatesInGardenWorktree(t *testing.T) { //nolint:paralleltest // sets PATH and git identity
	inst, _ := gardenRepo(t)
	storeVectors(t, inst, map[string][]float32{"api-error-format": planeVec(0, 0), "request-id-propagation": planeVec(0, 0.1)})
	res, err := Start(context.Background(), inst, now, Owner{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(res.PlanFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"id": "merge-duplicates:api-error-format+request-id-propagation"`) || !strings.Contains(string(raw), `"signal": "dense"`) {
		t.Fatalf("no dense task in the worktree plan:\n%s", raw)
	}
}
