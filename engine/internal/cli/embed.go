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
)

func init() { register(newEmbedCmd) }

// embedFix is the remedy for a missing or damaged model.
const embedFix = "strata embed install"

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
			if inst, err := a.instance(); err == nil {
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
			fmt.Sprintf("vectors    %d of %d documents (shards and inbox items)", st.Vectors, st.Eligible))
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
type denseModel interface {
	embed.Embedder
	Close() error
}

// openDenseModel loads the installed model (a variable so tests can supply
// a small deterministic embedder).
var openDenseModel = func() (denseModel, error) {
	m, err := loadModel()
	if err != nil {
		return nil, err
	}
	return m, nil
}

// denseInlineMax is the most missing vectors a search embeds inline; more
// (a first index of a large knowledge base) is left to `strata embed index`.
// A variable so tests can lower it.
var denseInlineMax = 200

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

// denseEmbedder returns the model to fuse with lexical search, or nil (with
// one advisory line on stderr) when search.dense is auto but dense search
// cannot run. It fills missing vectors first unless --no-refresh.
func (a *app) denseEmbedder(ctx context.Context, inst *config.Instance, ix *index.Index) denseModel {
	if inst.Config.Search.Dense != config.DenseAuto {
		return nil
	}
	if !modelPresent() {
		return nil // not installed: lexical search, silently (the default is "auto")
	}
	if !a.g.noRefresh {
		if have, eligible, err := ix.VectorCounts(ctx, embed.VectorModelID); err == nil && eligible-have > denseInlineMax {
			a.warnf("dense search skipped: %d documents need vectors; run `strata embed index` once (about 40 ms each); results are lexical only", eligible-have)
			return nil
		}
	}
	m, err := openDenseModel()
	if err != nil {
		a.warnf("dense search skipped (search.dense = \"auto\"): %v (fix: %s); results are lexical only", err, embedFix)
		return nil
	}
	if !a.g.noRefresh {
		_, err := ix.SyncVectors(ctx, m, func(n int) {
			if n >= 10 && !a.g.quiet {
				_, _ = fmt.Fprintf(a.io.Err, "strata: embedding %d documents for dense search (once; later refreshes embed only changed documents)\n", n)
			}
		})
		if err != nil {
			a.warnf("dense vectors not refreshed: %v", err)
		}
	}
	have, _, err := ix.VectorCounts(ctx, m.ModelID())
	if err != nil || have == 0 {
		_ = m.Close()
		a.warnf("dense search skipped: the index has no vectors yet (fix: strata embed index); results are lexical only")
		return nil
	}
	return m
}
