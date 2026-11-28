package index

import (
	"github.com/zbmowrey/strata/engine/internal/doc"
	"github.com/zbmowrey/strata/engine/internal/schema"
	"github.com/zbmowrey/strata/engine/internal/textsim"
)

// LiveShard reports whether r takes part in duplicate detection and the
// orphan analysis: a public shard whose status is active, draft or unset.
func (r *Record) LiveShard() bool {
	if r.Kind != "shard" || r.Private {
		return false
	}
	switch r.Status {
	case "", "active", "draft":
		return true
	default:
		return false
	}
}

// DupDoc returns r as the duplicate detector's document (one detector for
// the gardener, strata-lint and `strata new shard`; D-016).
func (r *Record) DupDoc() textsim.Doc {
	var distinct []string
	if list, ok := r.Meta[schema.KeyDistinctFrom].([]any); ok {
		for _, v := range list {
			if s := doc.Scalar(v); s != "" {
				distinct = append(distinct, s)
			}
		}
	}
	return textsim.Doc{ID: r.ID, Title: r.Title, Summary: r.Summary, Body: r.Body, Aliases: r.Aliases, Distinct: distinct}
}
