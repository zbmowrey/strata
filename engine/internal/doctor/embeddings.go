package doctor

import (
	"fmt"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/index"
)

const checkEmbeddings = "embeddings"

// embeddings reports dense search readiness (docs/embeddings.md): off,
// model missing, installed but not indexed, or installed and indexed.
// --fix embeds the missing vectors; it never downloads the model.
func (d *doctor) embeddings() []Check {
	dir, err := embed.DefaultDir()
	if err != nil {
		return []Check{{Name: checkEmbeddings, Status: Warn, Message: err.Error()}}
	}
	st := embed.Stat(dir, embed.Files)
	if d.inst.Config.Search.Dense != config.DenseAuto {
		msg := "dense search off (search.dense = \"off\")"
		if st.Installed {
			msg += "; model installed at " + dir + " — set [search] dense = \"auto\" to use it"
		}
		return []Check{{Name: checkEmbeddings, Status: Info, Message: msg}}
	}
	if !st.Installed {
		if embed.AnyPresent(dir, embed.Files) { // some files present: a damaged install
			return []Check{{Name: checkEmbeddings, Status: Warn, Message: fmt.Sprintf("the embedding model in %s is incomplete (%s); searches are lexical only", dir, strings.Join(st.Missing, ", ")), Fix: "strata embed install"}}
		}
		return []Check{{Name: checkEmbeddings, Status: Info, Message: "semantic (dense) search is available but not installed; searches are lexical only", Fix: "strata embed install (~134 MB, one-time)"}}
	}
	ix, _, err := index.Open(d.ctx, d.inst, index.Options{NoRefresh: true})
	if err != nil {
		return []Check{{Name: checkEmbeddings, Status: Fail, Message: err.Error(), Fix: indexFix}}
	}
	defer func() { _ = ix.Close() }()
	have, eligible, err := ix.VectorCounts(d.ctx, embed.VectorModelID)
	if err != nil {
		return []Check{{Name: checkEmbeddings, Status: Fail, Message: err.Error(), Fix: indexFix}}
	}
	if have >= eligible {
		return []Check{{Name: checkEmbeddings, Status: OK, Message: fmt.Sprintf("%s installed; %d of %d documents have vectors", embed.ModelID, have, eligible)}}
	}
	c := Check{Name: checkEmbeddings, Status: Warn, Message: fmt.Sprintf("%s installed but only %d of %d documents have vectors", embed.ModelID, have, eligible), Fix: "strata embed index (or any search)"}
	if d.opt.Fix {
		if n, err := fillVectors(d, ix, dir); err == nil {
			c.Fixed, c.Message = true, c.Message+fmt.Sprintf(" — embedded %d", n)
		}
	}
	return []Check{c}
}

func fillVectors(d *doctor, ix *index.Index, dir string) (int, error) {
	m, err := embed.Load(dir, embed.ModelID)
	if err != nil {
		return 0, fmt.Errorf("load model: %w", err)
	}
	defer func() { _ = m.Close() }()
	st, err := ix.SyncVectors(d.ctx, m, nil)
	return st.Embedded, err
}
