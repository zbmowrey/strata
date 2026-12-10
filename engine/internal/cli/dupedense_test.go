package cli

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// fixedModel embeds every text as one vector and counts the calls.
type fixedModel struct {
	vec   []float32
	calls int
}

func (*fixedModel) ModelID() string                 { return embed.VectorModelID }
func (m *fixedModel) Embed(string) []float32        { m.calls++; return m.vec }
func (m *fixedModel) EmbedQuery(s string) []float32 { return m.Embed(s) }
func (*fixedModel) Close() error                    { return nil }
func angleVec(angle float64) []float32 {
	return []float32{float32(math.Cos(angle)), float32(math.Sin(angle)), 0}
}

func withModel(t *testing.T, open func() (denseModel, error)) {
	t.Helper()
	prev, prevPresent := openDenseModel, modelPresent
	openDenseModel, modelPresent = open, func() bool { return true }
	t.Cleanup(func() { openDenseModel, modelPresent = prev, prevPresent })
}

// vectorInstance is instance-basic with stored embeddings for three shards:
// the query vector (angle 0) has cosine 0.98 with api-error-format, 0.83
// with rate-limit-headers and 0.36 with image-tagging.
func vectorInstance(t *testing.T, extraConfig string) string {
	t.Helper()
	dir := denseInstance(t)
	if extraConfig != "" {
		raw, err := os.ReadFile(dir + "/.strata/config.toml")
		if err != nil {
			t.Fatal(err)
		}
		testutil.WriteFile(t, dir, ".strata/config.toml", string(raw)+extraConfig)
	}
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ix, _, err := index.Open(ctx, inst, index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	for id, angle := range map[string]float64{"api-error-format": 0.2, "rate-limit-headers": 0.6, "image-tagging": 1.2} {
		v := angleVec(angle)
		if _, err := ix.DB().ExecContext(ctx, "INSERT OR REPLACE INTO vectors(doc, model, dim, vec) SELECT rowid, ?, ?, ? FROM docs WHERE id = ?", embed.VectorModelID, len(v), index.EncodeVector(v), id); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const paraphrase = "Failures from the service come back as a structured JSON document describing what went wrong"

func TestFileNewDenseDuplicate(t *testing.T) { //nolint:paralleltest // replaces the package-level model loader
	t.Setenv(NowEnv, "2026-11-07T12:00:00Z")
	m := &fixedModel{vec: angleVec(0)}
	withModel(t, func() (denseModel, error) { return m, nil })
	dir := vectorInstance(t, "")
	out, _, code := run(t, "--root", dir, "capture", paraphrase)
	if code != 0 {
		t.Fatalf("capture: %d %q", code, out)
	}
	item := strings.SplitN(out, "\n", 2)[0]
	args := []string{"--root", dir, "file", item, "--new", "api/http/failure-document", "--title", "Failures are structured documents"}
	out, errOut, code := run(t, args...)
	if code != fail.Blocking || out != "" {
		t.Fatalf("a paraphrased duplicate must block: %d %q %q", code, out, errOut)
	}
	for _, want := range []string{
		"likely duplicate: api-error-format  knowledge/api/http/api-error-format.md  embedding cosine 0.98",
		"likely duplicate of api-error-format",
		"strata file " + item + " --into api-error-format",
		"--distinct-from api-error-format",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if _, err := os.Stat(dir + "/" + item); err != nil {
		t.Fatalf("the item must survive a refusal: %v", err)
	}
	// Reviewed and distinct: the shard is created and records it.
	out, errOut, code = run(t, append(args, "--distinct-from", "api-error-format")...)
	if code != 0 || !strings.Contains(out, "knowledge/api/http/failure-document.md") {
		t.Fatalf("distinct-from: %d %q %q", code, out, errOut)
	}
	raw, _ := os.ReadFile(dir + "/knowledge/api/http/failure-document.md")
	if !strings.Contains(string(raw), "distinct_from: [api-error-format]") {
		t.Fatalf("distinct_from not recorded:\n%s", raw)
	}
	// `new shard` runs the same check.
	_, errOut, code = run(t, "--root", dir, "new", "shard", "api/http/failure-shape", "--type", "fact", "--title", "Failure responses have one shape")
	if code != fail.Blocking || !strings.Contains(errOut, "api-error-format") || !strings.Contains(errOut, "embedding cosine 0.98") {
		t.Fatalf("new shard: %d %q", code, errOut)
	}
}

func TestFileNewDenseThresholdConfig(t *testing.T) { //nolint:paralleltest // replaces the package-level model loader
	t.Setenv(NowEnv, "2026-11-07T12:00:00Z")
	withModel(t, func() (denseModel, error) { return &fixedModel{vec: angleVec(0)}, nil })
	file := func(dir string) (string, int) {
		out, _, _ := run(t, "--root", dir, "capture", paraphrase)
		_, errOut, code := run(t, "--root", dir, "file", strings.SplitN(out, "\n", 2)[0], "--new", "api/http/failure-document", "--title", "Failures are structured documents")
		return errOut, code
	}
	// A stricter threshold lets the 0.98 neighbour pass; a looser one also
	// refuses the 0.83 neighbour; 0 turns the dense signal off.
	if errOut, code := file(vectorInstance(t, "\n[dupes]\ndense_threshold = 0.99\n")); code != 0 {
		t.Fatalf("threshold 0.99: %d %q", code, errOut)
	}
	errOut, code := file(vectorInstance(t, "\n[dupes]\ndense_threshold = 0.8\n"))
	if code != fail.Blocking || !strings.Contains(errOut, "api-error-format") || !strings.Contains(errOut, "rate-limit-headers") || strings.Contains(errOut, "image-tagging") {
		t.Fatalf("threshold 0.8: %d %q", code, errOut)
	}
	if errOut, code := file(vectorInstance(t, "\n[dupes]\ndense_threshold = 0\n")); code != 0 {
		t.Fatalf("threshold 0: %d %q", code, errOut)
	}
}

// TestFileNewDenseDegrades: no model, a model that fails to load, or no
// stored vectors all leave the lexical check, without a word on stderr.
func TestFileNewDenseDegrades(t *testing.T) { //nolint:paralleltest // replaces the package-level model loader
	t.Setenv(NowEnv, "2026-11-07T12:00:00Z")
	file := func(dir string) {
		t.Helper()
		out, _, _ := run(t, "--root", dir, "capture", paraphrase)
		out, errOut, code := run(t, "--root", dir, "file", strings.SplitN(out, "\n", 2)[0], "--new", "api/http/failure-document", "--title", "Failures are structured documents")
		if code != 0 || errOut != "" || !strings.Contains(out, "failure-document.md") {
			t.Fatalf("want a silent lexical create: %d %q %q", code, out, errOut)
		}
	}
	file(vectorInstance(t, "")) // the model is not installed
	withModel(t, func() (denseModel, error) { return nil, errors.New("damaged model") })
	file(vectorInstance(t, ""))
	m := &fixedModel{vec: angleVec(0)}
	withModel(t, func() (denseModel, error) { return m, nil })
	file(denseInstance(t)) // installed, but no vectors stored
	if m.calls != 0 {
		t.Fatalf("the model must not load without stored vectors: %d calls", m.calls)
	}
}

func TestCaptureNearestNeighbours(t *testing.T) { //nolint:paralleltest // replaces the package-level model loader
	t.Setenv(NowEnv, "2026-11-07T12:00:00Z")
	withModel(t, func() (denseModel, error) { return &fixedModel{vec: angleVec(0)}, nil })
	dir := vectorInstance(t, "")
	out, errOut, code := run(t, "--root", dir, "capture", paraphrase)
	if code != 0 || errOut != "" {
		t.Fatalf("capture: %d %q %q", code, out, errOut)
	}
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], "knowledge/_inbox/") || !strings.HasPrefix(lines[1], "related: api-error-format  (likely duplicate, cosine 0.98)") {
		t.Fatalf("the likely duplicate comes first after the path:\n%s", out)
	}
	if !strings.Contains(out, "related: rate-limit-headers  ") || strings.Contains(out, "image-tagging") {
		t.Fatalf("neighbours above the floor only:\n%s", out)
	}
	out, _, code = run(t, "--root", dir, "--format", "json", "capture", paraphrase)
	var res struct {
		Related []relatedShard `json:"related"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || len(res.Related) < 2 {
		t.Fatalf("json: %d %q", code, out)
	}
	if r := res.Related[0]; r.ID != "api-error-format" || r.Cosine != 0.98 || !r.Duplicate || r.Path == "" || r.Type == "" {
		t.Fatalf("json duplicate: %+v", r)
	}
	// Lexical hits keep their place; the embedding neighbour follows them.
	last := res.Related[len(res.Related)-1]
	if last.ID != "rate-limit-headers" || last.Cosine != 0.83 || last.Duplicate || last.Title == "" {
		t.Fatalf("json neighbour: %+v", res.Related)
	}
}

func TestGardenDismissCLI(t *testing.T) {
	t.Parallel()
	dir := testutil.CopyFixture(t, "instance-basic")
	out, errOut, code := run(t, "--root", dir, "garden", "dismiss", "scriptify:bash:00000000000000aa", "--reason", "one-off")
	if code != 0 || out != "scriptify:bash:00000000000000aa\n" {
		t.Fatalf("dismiss: %d %q %q", code, out, errOut)
	}
	raw, err := os.ReadFile(dir + "/.strata/garden/dismissed.jsonl")
	if err != nil || !strings.Contains(string(raw), `"id":"scriptify:bash:00000000000000aa"`) || !strings.Contains(string(raw), `"reason":"one-off"`) {
		t.Fatalf("dismissed file: %v %q", err, raw)
	}
	if _, errOut, code = run(t, "--root", dir, "garden", "dismiss", "reverify-drift:x"); code != fail.Usage || !strings.Contains(errOut, "only scriptify tasks") {
		t.Fatalf("non-dismissable: %d %q", code, errOut)
	}
}

// TestFileNewRelatedList: neighbours under the duplicate threshold and at or
// above `[dupes] dense_advisory` are listed on stderr and do not block.
func TestFileNewRelatedList(t *testing.T) { //nolint:paralleltest // replaces the package-level model loader
	t.Setenv(NowEnv, "2026-11-07T12:00:00Z")
	withModel(t, func() (denseModel, error) { return &fixedModel{vec: angleVec(0)}, nil })
	file := func(dir string, extra ...string) (string, string, int) {
		out, _, _ := run(t, "--root", dir, "capture", paraphrase)
		args := append([]string{"--root", dir, "file", strings.SplitN(out, "\n", 2)[0], "--new", "api/http/failure-document", "--title", "Failures are structured documents"}, extra...)
		return run(t, args...)
	}
	// Defaults (0.88, 0.75): the 0.98 neighbour blocks, the 0.83 one is listed beside it.
	_, errOut, code := file(vectorInstance(t, ""))
	if code != fail.Blocking || !strings.Contains(errOut, "likely duplicate: api-error-format") ||
		!strings.Contains(errOut, "strata: related: rate-limit-headers  knowledge/api/http/rate-limit-headers.md  embedding cosine 0.83  ") || strings.Contains(errOut, "image-tagging") {
		t.Fatalf("defaults: %d %q", code, errOut)
	}
	// A threshold above both: the shard is created and both are listed, nearest first, with the hint.
	out, errOut, code := file(vectorInstance(t, "\n[dupes]\ndense_threshold = 0.99\n"))
	first, second := strings.Index(errOut, "related: api-error-format"), strings.Index(errOut, "related: rate-limit-headers")
	if code != 0 || !strings.Contains(out, "failure-document.md") || first < 0 || second < first || !strings.Contains(errOut, relatedHint) || strings.Contains(errOut, "likely duplicate") {
		t.Fatalf("threshold 0.99: %d %q %q", code, out, errOut)
	}
	// JSON carries them as candidates marked related.
	out, _, code = file(vectorInstance(t, "\n[dupes]\ndense_threshold = 0.99\n"), "--format", "json")
	var res struct {
		Candidates []struct {
			ID      string
			Related bool
			Cosine  float64
		}
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != 0 || len(res.Candidates) != 2 || !res.Candidates[0].Related || res.Candidates[0].ID != "api-error-format" || res.Candidates[0].Cosine != 0.98 {
		t.Fatalf("json: %d %v %q", code, err, out)
	}
	// The floor off restores the silent create; the refusal off keeps the list.
	if _, errOut, code := file(vectorInstance(t, "\n[dupes]\ndense_threshold = 0.99\ndense_advisory = 0\n")); code != 0 || errOut != "" {
		t.Fatalf("advisory 0: %d %q", code, errOut)
	}
	if _, errOut, code := file(vectorInstance(t, "\n[dupes]\ndense_threshold = 0\n")); code != 0 || !strings.Contains(errOut, "related: api-error-format") {
		t.Fatalf("threshold 0: %d %q", code, errOut)
	}
}
