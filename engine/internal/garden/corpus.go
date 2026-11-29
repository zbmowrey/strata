package garden

import (
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/index"
)

// corpusData is the public corpus as seen by the analyses.
type corpusData struct {
	byID    map[string]*index.Record
	alias   map[string]string // lowercase alias → id
	inbound map[string][]string
	reach   map[string]int  // id → files linking to it that count for link/orphan
	recs    []*index.Record // every public record, sorted by id
	shards  []*index.Record // active/draft public shards, sorted by id
	private map[string]bool // private shard ids and lowercase aliases: existence only, never planned on
}

// loadCorpus extracts every public record (never the private tier) and
// derives ids, aliases and inbound links.
func loadCorpus(inst *config.Instance) (*corpusData, error) {
	all, err := index.Scan(inst)
	if err != nil {
		return nil, err
	}
	d := &corpusData{byID: map[string]*index.Record{}, alias: map[string]string{}, inbound: map[string][]string{}, private: map[string]bool{}}
	for i := range all {
		rec := &all[i]
		if rec.Private {
			d.notePrivate(rec)
			continue
		}
		d.recs = append(d.recs, rec)
	}
	slices.SortFunc(d.recs, func(a, b *index.Record) int { return strings.Compare(a.ID, b.ID) })
	for _, rec := range d.recs {
		if _, dup := d.byID[rec.ID]; !dup {
			d.byID[rec.ID] = rec
		}
		for _, a := range rec.Aliases {
			d.alias[strings.ToLower(a)] = rec.ID
		}
		if rec.LiveShard() {
			d.shards = append(d.shards, rec)
		}
	}
	for _, rec := range d.recs {
		for _, l := range rec.Links {
			if dst, ok := d.resolve(l.Dst); ok && dst != rec.ID {
				d.inbound[dst] = append(d.inbound[dst], rec.ID)
			}
		}
	}
	d.buildReach()
	return d, nil
}

// notePrivate records a private shard's id and aliases for existence checks.
func (d *corpusData) notePrivate(rec *index.Record) {
	if rec.Kind != string(corpus.Shard) {
		return
	}
	d.private[rec.ID] = true
	for _, a := range rec.Aliases {
		d.private[strings.ToLower(a)] = true
	}
}

// resolve maps a link target to a document id.
func (d *corpusData) resolve(target string) (string, bool) {
	if _, ok := d.byID[target]; ok {
		return target, true
	}
	id, ok := d.alias[strings.ToLower(target)]
	return id, ok
}

// unresolvedShards lists the entries of a `shards:` list that name no shard
// (by id or alias, any status, either tier), in list order.
func (d *corpusData) unresolvedShards(refs []string) []string {
	var out []string
	for _, ref := range refs {
		if id, ok := d.resolve(ref); ok && d.byID[id].Kind == string(corpus.Shard) {
			continue
		}
		if d.private[ref] || d.private[strings.ToLower(ref)] {
			continue
		}
		out = append(out, ref)
	}
	return out
}

// inboundFrom reports inbound links from documents other than hubs.
func (d *corpusData) inboundFrom(id string, skipKinds ...string) int {
	n := 0
	for _, src := range d.inbound[id] {
		if r := d.byID[src]; r != nil && !slices.Contains(skipKinds, r.Kind) {
			n++
		}
	}
	return n
}

// reachable counts the distinct files whose wikilinks make id reachable,
// as strata-lint's link/orphan counts them.
func (d *corpusData) reachable(id string) int { return d.reach[id] }

// buildReach counts, per target, the distinct live (unarchived) files that
// make it reachable as strata-lint's link/orphan counts them (corpus.Reach):
// wikilinks from shards, playbooks and project files, and the `shards:`
// lists of playbooks, project.md files and script manifests. Hubs, inbox
// items and questions do not count, nor do other frontmatter references
// (supersedes, superseded_by).
func (d *corpusData) buildReach() {
	d.reach = map[string]int{}
	seen := map[[2]string]bool{}
	for _, src := range d.recs {
		if src.Status == "archived" {
			continue
		}
		wikilinks, shardRefs := corpus.Reach(corpus.Kind(src.Kind), src.Type)
		for _, l := range src.Links {
			counts := (wikilinks && l.Kind == index.LinkWiki) || (shardRefs && l.Kind == index.LinkShardRef)
			dst, ok := d.resolve(l.Dst)
			key := [2]string{src.Src, dst}
			if !counts || !ok || dst == src.ID || seen[key] {
				continue
			}
			seen[key] = true
			d.reach[dst]++
		}
	}
}

// metaInt reads an integer frontmatter value.
func metaInt(r *index.Record, key string) int {
	switch v := r.Meta[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case uint64:
		return int(v) //nolint:gosec // G115: frontmatter counters are small
	case float64:
		return int(v)
	}
	return 0
}
