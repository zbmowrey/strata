package doctor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// fakeInstall creates sparse files with the pinned sizes: enough for the
// cheap installed check, not a loadable model.
func fakeInstall(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, f := range embed.Files {
		fh, err := os.Create(filepath.Join(dir, f.Name))
		if err != nil {
			t.Fatal(err)
		}
		if err := fh.Truncate(f.Size); err != nil {
			t.Fatal(err)
		}
		_ = fh.Close()
	}
}

func TestEmbeddingsCheck(t *testing.T) { //nolint:paralleltest // sets STRATA_MODEL_DIR
	model := filepath.Join(t.TempDir(), "model")
	t.Setenv(embed.DirEnv, model)
	dir := testutil.CopyFixture(t, "instance-basic")
	inst, err := config.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	d := &doctor{ctx: ctx, inst: inst, opt: Options{Now: now}}
	inst.Config.Search.Dense = config.DenseOff
	check := func() Check {
		t.Helper()
		cs := d.embeddings()
		if len(cs) != 1 || cs[0].Name != checkEmbeddings {
			t.Fatalf("checks: %+v", cs)
		}
		return cs[0]
	}
	if c := check(); c.Status != Info || !strings.Contains(c.Message, "off") || strings.Contains(c.Message, "installed") {
		t.Fatalf("off: %+v", c)
	}
	inst.Config.Search.Dense = config.DenseAuto
	if c := check(); c.Status != Info || !strings.HasPrefix(c.Fix, "strata embed install") || !strings.Contains(c.Message, "not installed") {
		t.Fatalf("missing: %+v", c)
	}
	if err := os.MkdirAll(model, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(model, "vocab.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := check(); c.Status != Warn || !strings.Contains(c.Message, "incomplete") {
		t.Fatalf("damaged: %+v", c)
	}
	fakeInstall(t, model)
	ix, _, err := index.Open(ctx, inst, index.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	d.opt.Fix = true // the sparse model cannot load, so the fix fails and is not claimed
	if c := check(); c.Status != Warn || c.Fixed || !strings.Contains(c.Message, "only 0 of") || !strings.HasPrefix(c.Fix, "strata embed index") {
		t.Fatalf("not indexed: %+v", c)
	}
	if _, err := ix.SyncVectors(ctx, &testutil.FakeEmbedder{Model: embed.VectorModelID}, nil); err != nil { // the id a loaded model stores
		t.Fatal(err)
	}
	if c := check(); c.Status != OK || !strings.Contains(c.Message, "42 of 42") {
		t.Fatalf("indexed: %+v", c)
	}
	inst.Config.Search.Dense = config.DenseOff
	if c := check(); c.Status != Info || !strings.Contains(c.Message, "set [search] dense = \"auto\"") {
		t.Fatalf("off with model: %+v", c)
	}
}
