package lint

import (
	"bytes"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/hubs"
	"github.com/zbmowrey/strata/engine/internal/schema"
)

// FillMarker opens the explicit template placeholder (docs/spec/14 §4).
const FillMarker = schema.FillMarker

// todoLine matches the TODO skeleton lines `strata new shard` writes
// ("TODO: state the claim…", "1. TODO"): a line that starts with "TODO:",
// or a list item that is only "TODO".
var todoLine = regexp.MustCompile(`^\s*(?:TODO:|(?:[-*+]|\d+[.)])?\s*TODO\s*$)`)

// completeness runs the stage-aware write-time rules for one selected item.
func (t *table) completeness(it *item, opt Options) []finding.Finding {
	if opt.Stage == "" || it.doc == nil || it.doc.Raw == nil || it.err != nil {
		return nil
	}
	switch it.file.Kind {
	case corpus.Shard:
		out := placeholders(it, opt)
		if f, ok := t.orphan(it, opt); ok {
			out = append(out, f)
		}
		out = append(out, t.duplicateOf(it, opt)...)
		return append(out, t.newTags(it, opt)...)
	case corpus.Inbox:
		if f, ok := unfiled(it, opt); ok {
			return []finding.Finding{f}
		}
	case corpus.Hub, corpus.Question, corpus.Script, corpus.Playbook, corpus.Project:
		// No write-time completeness rules.
	}
	return nil
}

// orphan flags a shard nothing makes reachable (inboundCount; D-033's
// definition, at write time without the age gate). The only live public
// shard is exempt: nothing exists that could link to it
// (corpus.SoleShardExempt, shared with fix-orphan).
func (t *table) orphan(it *item, opt Options) (finding.Finding, bool) {
	sev, ok := StageSeverity(RuleOrphan, opt.Stage, opt.Scope.ownAt(opt.Stage, it.file.Rel))
	if !ok || !liveShard(it) || t.inboundCount(it.id) > 0 || t.soleShard() {
		return finding.Finding{}, false
	}
	return finding.Finding{
		Rule: RuleOrphan, Severity: sev, File: it.file.Rel, Line: 1, Col: 1,
		Message: fmt.Sprintf("no shard, playbook, project file or script links to %q (hubs do not count)", it.id),
		FixHint: "link it from a related shard: a sibling in the same topic, or the shard this claim refines ([[" + it.id + "]])",
	}, true
}

// inboundCount counts documents linking to id that make it reachable
// (corpus.Reach): wikilinks from live shards, playbooks and project files,
// and the `shards:` lists of playbooks, project.md files and script
// manifests. Hubs, inbox items and questions do not count, nor do other
// frontmatter references (supersedes); archived files do not count; the
// private tier counts only for private targets. Each source counts once.
func (t *table) inboundCount(id string) int {
	t.inboundOnce.Do(t.buildInbound)
	return t.inbound[id]
}

// soleShard reports whether the corpus holds at most one live public shard
// (corpus.SoleShardExempt).
func (t *table) soleShard() bool {
	t.inboundOnce.Do(t.buildInbound)
	return corpus.SoleShardExempt(t.liveShards)
}

func (t *table) buildInbound() {
	t.inbound = map[string]int{}
	for _, src := range t.items {
		if liveShard(src) {
			t.liveShards++
		}
		if src.doc == nil || src.file.Archived {
			continue
		}
		seen := map[string]bool{}
		for _, target := range reachTargets(src) {
			dst, ok := t.resolveShard(target)
			if !ok || dst == src || seen[dst.id] {
				continue
			}
			if src.file.Private && !dst.file.Private {
				continue
			}
			seen[dst.id] = true
			t.inbound[dst.id]++
		}
	}
}

// reachTargets lists the link targets of src that count for reachability
// (corpus.Reach): its wikilinks and its `shards:` list, as its kind allows.
func reachTargets(src *item) []string {
	wikilinks, shardRefs := corpus.Reach(src.file.Kind, src.file.Role)
	var out []string
	if wikilinks {
		for _, l := range src.doc.Links {
			out = append(out, l.Target)
		}
	}
	if shardRefs && src.meta != nil {
		out = append(out, src.meta.Strings(corpus.ShardRefKey)...)
	}
	return out
}

// resolveShard resolves a link target (id or alias) to a shard.
func (t *table) resolveShard(target string) (*item, bool) {
	if target == "" {
		return nil, false
	}
	if canon, ok := t.aliases[target]; ok && len(t.knowledge[target]) == 0 {
		target = canon
	}
	for _, it := range t.knowledge[target] {
		if it.file.Kind == corpus.Shard {
			return it, true
		}
	}
	return nil, false
}

// placeholders flags template markers left in a shard's title, summary or
// body, mirroring script/placeholder for manifests.
func placeholders(it *item, opt Options) []finding.Finding {
	if it.file.Archived {
		return nil
	}
	sev, ok := StageSeverity(RulePlaceholder, opt.Stage, opt.Scope.ownAt(opt.Stage, it.file.Rel))
	if !ok {
		return nil
	}
	mk := func(line, col int, where string) finding.Finding {
		return finding.Finding{
			Rule: RulePlaceholder, Severity: sev, File: it.file.Rel, Line: max(line, 1), Col: max(col, 1),
			Message: where + " still holds a template placeholder", FixHint: "replace the placeholder with the real content",
		}
	}
	var out []finding.Finding
	for _, key := range []string{"title", "summary"} {
		if schema.IsPlaceholder(it.meta.String(key)) {
			line, col := it.meta.Pos(key)
			out = append(out, mk(line, col, key))
		}
	}
	it.doc.ProseLines(func(line int, s string) {
		if todoLine.MatchString(s) || strings.Contains(s, FillMarker) {
			out = append(out, mk(line, 1, "body"))
		}
	})
	return out
}

// unfiled flags an inbox item that is neither filed (deleted) nor deferred.
// Own work is the session's capture (its session: key) or an inbox path in
// the session's own-work set at stop, and a newly added inbox file at commit.
func unfiled(it *item, opt Options) (finding.Finding, bool) {
	if strings.TrimSpace(it.meta.String(schema.KeyDeferred)) != "" {
		return finding.Finding{}, false
	}
	var own bool
	switch opt.Stage {
	case StageStop:
		s := opt.Scope
		own = s.own(it.file.Rel) || s.Session != "" && it.meta.String("session") == s.Session
	case StageCommit:
		own = opt.Scope.added(it.file.Rel)
	default:
	}
	sev, ok := StageSeverity(RuleUnfiled, opt.Stage, own)
	if !ok {
		return finding.Finding{}, false
	}
	msg := "inbox item is not filed or deferred"
	switch {
	case own && opt.Stage == StageCommit:
		msg = "newly added inbox item is not filed or deferred"
	case own:
		msg = "this session's inbox item is not filed or deferred"
	}
	return finding.Finding{
		Rule: RuleUnfiled, Severity: sev, File: it.file.Rel, Line: 1, Col: 1, Message: msg,
		FixHint: "file it: `strata file " + it.file.Rel + " --into <id>` (after merging it into that shard) or `--new <domain>/<topic>/<id>`; or `--defer \"<reason>\"` / `--drop \"<reason>\"`",
	}, true
}

// staleHubs compares each in-scope hub (and the root index) with its
// regenerated form. A hub is in scope when it, or a shard of its domain, is
// selected; the index when any hub is. Only existing hub files are checked:
// creating missing ones is `strata hubs`' job.
func staleHubs(items []*item, layout corpus.Layout, opt Options) []finding.Finding {
	sev, ok := StageSeverity(RuleHubsStale, opt.Stage, true)
	if !ok {
		return nil
	}
	m := collectHubs(items, layout, opt)
	if len(m.files) == 0 && m.index == nil {
		return nil
	}
	names := m.domainNames()
	summaries, counts := map[string]string{}, map[string]int{}
	var out []finding.Finding
	for _, d := range names {
		counts[d] = len(m.entries[d])
		var raw []byte
		hub := m.files[d]
		if hub != nil {
			raw = hub.doc.Raw
		}
		want, summary := hubs.Domain(raw, d, m.entries[d])
		summaries[d] = summary
		if hub != nil && m.scope[d] && !bytes.Equal(want, raw) {
			out = append(out, staleFinding(sev, hub.file.Rel))
		}
	}
	if m.index != nil && m.indexInScope && !bytes.Equal(hubs.Index(names, counts, summaries), m.index.doc.Raw) {
		out = append(out, staleFinding(sev, m.index.file.Rel))
	}
	return out
}

func staleFinding(sev, rel string) finding.Finding {
	return finding.Finding{
		Rule: RuleHubsStale, Severity: sev, File: rel, Line: 1, Col: 1,
		Message: "hub differs from its regenerated form", FixHint: "run `strata hubs && git add " + path.Dir(rel) + "`, then retry the commit (hubs are generated; never edit them by hand)",
	}
}

// hubModel is the corpus as the hubs see it.
type hubModel struct {
	entries      map[string][]hubs.Entry
	files        map[string]*item // domain → existing hub file
	scope        map[string]bool  // domains whose hub is in scope
	index        *item
	indexInScope bool
}

func collectHubs(items []*item, layout corpus.Layout, opt Options) *hubModel {
	m := &hubModel{entries: map[string][]hubs.Entry{}, files: map[string]*item{}, scope: map[string]bool{}}
	k := layout.Knowledge + "/"
	for _, it := range items {
		if it.doc == nil || it.doc.Raw == nil {
			continue
		}
		sel := selected(it.file, opt)
		switch it.file.Kind {
		case corpus.Hub:
			m.addHub(it, k+hubs.Dir+"/", sel)
		case corpus.Shard:
			if it.err == nil && !it.file.Private { // unparsable shards are schema lint's business
				m.addShard(it, strings.TrimPrefix(it.file.Rel, k), sel)
			}
		case corpus.Inbox, corpus.Question, corpus.Script, corpus.Playbook, corpus.Project:
			// Not part of the hub model.
		}
	}
	return m
}

// addHub records an existing hub file (the root index or a domain hub).
func (m *hubModel) addHub(it *item, hubDir string, sel bool) {
	if it.file.Rel == hubDir+hubs.IndexName {
		m.index = it
		m.indexInScope = m.indexInScope || sel
		return
	}
	if d, ok := hubs.DomainOf(path.Base(it.file.Rel)); ok && path.Dir(it.file.Rel)+"/" == hubDir {
		m.files[d] = it
		m.mark(d, sel)
	}
}

// addShard lists a shard under its domain and marks that domain in scope
// when the shard is selected, listed or not (a status change drops it).
func (m *hubModel) addShard(it *item, rel string, sel bool) {
	d, topic, ok := hubs.Listed(rel, it.meta.String("status"))
	if ok {
		m.entries[d] = append(m.entries[d], hubs.Entry{ID: it.id, Topic: topic, Summary: it.meta.String("summary"), Updated: it.meta.String("updated")})
	} else {
		d, _, _ = strings.Cut(rel, "/")
	}
	m.mark(d, sel)
}

func (m *hubModel) mark(domain string, sel bool) {
	if sel {
		m.scope[domain] = true
		m.indexInScope = true
	}
}

func (m *hubModel) domainNames() []string {
	var names []string
	for d := range m.entries {
		names = append(names, d)
	}
	for d := range m.files {
		if _, ok := m.entries[d]; !ok {
			names = append(names, d)
		}
	}
	slices.Sort(names)
	return names
}
