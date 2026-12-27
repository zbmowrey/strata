package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/render"
	"github.com/zbmowrey/strata/engine/internal/search"
)

func init() { register(newEmbedCmd) }

// embedFix is the remedy for a missing or damaged model.
const embedFix = search.EmbedFix

func newEmbedCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "embed",
		Short: "Local embedding model for dense search: install, status, index, remove (docs/embeddings.md)",
	}
	cmd.AddCommand(newEmbedInstallCmd(a), newEmbedStatusCmd(a), newEmbedIndexCmd(a), newEmbedRemoveCmd(a))
	return cmd
}

func newEmbedInstallCmd(a *app) *cobra.Command {
	var from string
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Download the pinned model (~134 MB, sha256-verified) into the user cache; --from copies a local directory",
		Long: `Download BAAI/bge-small-en-v1.5 (pinned revision; model.safetensors, config.json,
vocab.txt, tokenizer_config.json; ~134 MB) from huggingface.co into
${XDG_CACHE_HOME:-~/.cache}/strata/models/bge-small-en-v1.5/ ($STRATA_MODEL_DIR overrides).
Every file is checked against a pinned sha256 and renamed into place only when it
matches. Re-running repairs missing or corrupt files and downloads nothing else.
This is the only strata command that uses the network. Offline: --from DIR copies
the four files from a directory (for example another machine's model directory).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := embed.DefaultDir()
			if err != nil {
				return err
			}
			in := &embed.Installer{Dir: dir, From: from}
			if !a.g.quiet {
				in.Log = a.io.Err
				src := "https://huggingface.co (" + embed.Repo + "@" + embed.Revision[:12] + ")"
				if from != "" {
					src = from
				}
				_, _ = fmt.Fprintf(a.io.Err, "strata: model %s: %s from %s into %s\n", embed.ModelID, embed.HumanBytes(embed.TotalSize(embed.Files)), src, dir)
			}
			got, err := in.Install(cmd.Context())
			if err != nil {
				return fail.Wrap(fail.Runtime, "re-run `strata embed install` (verified files are kept)", err)
			}
			if len(got) == 0 && !a.g.quiet {
				_, _ = fmt.Fprintln(a.io.Err, "strata: model already installed and verified")
			}
			if !a.g.quiet {
				_, _ = fmt.Fprintln(a.io.Err, "strata: next, run `strata embed index` in each knowledge base (about 40 ms per document, once); search uses dense results from then on")
			}
			return a.printf("%s\n", dir)
		},
	}
	cmd.Flags().StringVar(&from, "from", "", "copy the model files from this directory instead of downloading")
	return cmd
}

// embedStatus is `strata embed status --format json`.
type embedStatus struct {
	embed.Status
	Dense    string `json:"dense,omitempty"` // search.dense of the current instance
	Vectors  int    `json:"vectors"`
	Eligible int    `json:"eligible"`
	Instance bool   `json:"instance"`
}

func newEmbedStatusCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   cmdStatus,
		Short: "Is the model installed (path, size, model id), and how many documents have vectors",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			format, err := a.formatOr("line", "line", fmtJSON)
			if err != nil {
				return err
			}
			dir, err := embed.DefaultDir()
			if err != nil {
				return err
			}
			st := embedStatus{Status: embed.Stat(dir, embed.Files)}
			inst, err := a.instance()
			if fail.CodeOf(err) == fail.Format {
				return err
			}
			if err == nil {
				st.Instance, st.Dense = true, inst.Config.Search.Dense
				if st.Vectors, st.Eligible, err = vectorCounts(cmd.Context(), inst); err != nil {
					return err
				}
			}
			if format == fmtJSON {
				return render.JSON(a.io.Out, struct {
					embedStatus
					V int `json:"v"`
				}{st, 1})
			}
			return a.printEmbedStatus(st)
		},
	}
}

// vectorCounts reads the instance index's vector coverage without refreshing it.
func vectorCounts(ctx context.Context, inst *config.Instance) (have, eligible int, err error) {
	ix, _, err := index.Open(ctx, inst, index.Options{NoRefresh: true})
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = ix.Close() }()
	return ix.VectorCounts(ctx, embed.VectorModelID)
}

func (a *app) printEmbedStatus(st embedStatus) error {
	state := "installed"
	if !st.Installed {
		state = "not installed (" + embedFix + ")"
	}
	lines := []string{
		"model      " + embed.ModelID + " (" + embed.Repo + "@" + embed.Revision[:12] + ") — " + state,
		"path       " + st.Dir,
		"size       " + embed.HumanBytes(st.Bytes),
	}
	if st.Instance {
		lines = append(lines, "dense      search.dense = \""+st.Dense+"\"",
			fmt.Sprintf("vectors    %d of %d documents (shards, inbox items and scripts)", st.Vectors, st.Eligible))
	}
	for _, l := range lines {
		if err := a.printf("%s\n", l); err != nil {
			return err
		}
	}
	return nil
}

func newEmbedIndexCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "index",
		Short: "Refresh the index and embed every document that lacks a vector (search does this on demand)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			format, err := a.formatOr("line", "line", fmtJSON)
			if err != nil {
				return err
			}
			if _, err := a.instance(); err != nil { // before the model: no model must not hide it
				return err
			}
			m, err := openDenseModel()
			if err != nil {
				return err
			}
			defer func() { _ = m.Close() }()
			_, ix, err := a.openIndex(cmd.Context())
			if err != nil {
				return err
			}
			defer func() { _ = ix.Close() }()
			st, err := ix.SyncVectors(cmd.Context(), m, nil)
			if err != nil {
				return err
			}
			if st.Skipped {
				return fail.New(fail.Locked, "retry when the other strata process finishes", "another strata process holds the index lock")
			}
			have, eligible, err := ix.VectorCounts(cmd.Context(), m.ModelID())
			if err != nil {
				return err
			}
			if format == fmtJSON {
				return render.JSON(a.io.Out, map[string]any{"v": 1, "embedded": st.Embedded, "dropped": st.Dropped, "vectors": have, "eligible": eligible, "ms": st.Elapsed.Milliseconds()})
			}
			return a.printf("embedded %d documents in %s; %d of %d have vectors\n", st.Embedded, st.Elapsed.Round(time.Millisecond), have, eligible)
		},
	}
}

func newEmbedRemoveCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "remove",
		Short: "Delete the installed model (index vectors stay until the next refresh drops or replaces them)",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			dir, err := embed.DefaultDir()
			if err != nil {
				return err
			}
			removed, err := embed.Remove(dir, embed.Files)
			if err != nil {
				return err
			}
			if !removed {
				if !a.g.quiet {
					_, _ = fmt.Fprintln(a.io.Err, "strata: no model installed at "+dir)
				}
				return nil
			}
			return a.printf("%s\n", dir)
		},
	}
}

// denseModel is an embedder holding resources (the mapped weights).
type denseModel = search.DenseModel

// openDenseModel loads the installed model (a variable so tests can supply
// a small deterministic embedder).
var openDenseModel = func() (denseModel, error) {
	m, err := loadModel()
	if err != nil {
		return nil, err
	}
	return m, nil
}

// denseInline bounds the missing vectors one search embeds before it answers;
// later searches do the rest. The time limit is what counts on a busy
// machine: a document took 40 ms on an idle M4 Max and 184 ms at load 27, so
// 200 of them could outlast the 30 s the plugin's search tool waits.
// A variable so tests can lower it.
var denseInline = index.VectorLimit{Max: 200, Budget: 10 * time.Second}

// modelPresent reports whether any model file exists: a complete install, or
// a damaged one worth warning about. No files at all means not installed.
// A variable so tests can pair it with a fake openDenseModel.
var modelPresent = func() bool {
	dir, err := embed.DefaultDir()
	if err != nil {
		return false
	}
	return embed.AnyPresent(dir, embed.Files)
}

// loadModel opens the installed model, or explains how to install it.
func loadModel() (*embed.Model, error) {
	dir, err := embed.DefaultDir()
	if err != nil {
		return nil, err
	}
	if st := embed.Stat(dir, embed.Files); !st.Installed {
		return nil, fail.New(fail.Runtime, embedFix, "embedding model not installed in %s", dir)
	}
	m, err := embed.Load(dir, embed.ModelID)
	if err != nil {
		return nil, fail.Wrap(fail.Runtime, embedFix+" (repairs a damaged install)", err)
	}
	return m, nil
}

// openPipeline builds the shipped search pipeline over ix: the one
// constructor `strata search` and `strata bench retrieval` share
// (search.OpenPipeline), fed with this process's model loader and flags.
// inline bounds the missing vectors it embeds first.
func (a *app) openPipeline(ctx context.Context, ix *index.Index, inline index.VectorLimit) (*search.Pipeline, error) {
	return search.OpenPipeline(ctx, ix, search.PipelineOptions{
		OpenModel:    openDenseModel,
		ModelPresent: modelPresent,
		Warn:         a.warnf,
		Inline:       inline,
		NoRefresh:    a.g.noRefresh,
		Embedding: func(n int) {
			if n >= 10 && !a.g.quiet {
				_, _ = fmt.Fprintf(a.io.Err, "strata: embedding %d documents for dense search (once; later refreshes embed only changed documents)\n", n)
			}
		},
	})
}
