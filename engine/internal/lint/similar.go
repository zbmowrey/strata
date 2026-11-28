package lint

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/schema"
	"github.com/zbmowrey/strata/engine/internal/textsim"
)

// VocabularyFile lists tags that are deliberately new: one per line, `#`
// comments and blank lines ignored (docs/spec/02-knowledge.md §2.3).
const VocabularyFile = ".strata/vocabulary.txt"

// nearTags is how many existing tags a tag/new finding suggests, and
// nearDice the trigram similarity a suggestion needs.
const (
	nearTags = 3
	nearDice = 0.3
)

// LoadVocabulary reads the instance's vocabulary file (empty when absent).
func LoadVocabulary(inst *config.Instance) (map[string]bool, error) {
	raw, err := os.ReadFile(inst.Path(VocabularyFile))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("vocabulary: %w", err)
	}
	out := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		if t := strings.ToLower(strings.TrimSpace(line)); t != "" {
			out[t] = true
		}
	}
	return out, nil
}

// liveShard reports whether a shard must be linked and unique: a public,
// unarchived shard whose status is active, draft or unset.
func liveShard(it *item) bool {
	if it.file.Kind != corpus.Shard || it.file.Archived || it.file.Private || it.err != nil || it.doc == nil || it.doc.Raw == nil {
		return false
	}
	switch it.meta.String("status") {
	case "", "active", "draft":
		return true
	default:
		return false
	}
}

func dupDoc(it *item) textsim.Doc {
	m := it.meta
	return schema.DupDoc(it.id, m.String("title"), m.String("summary"), string(it.doc.Body()), m.Strings(schema.KeyAliases), m.Strings(schema.KeyDistinctFrom))
}

// buildDupes indexes the live public shards for dup/candidate.
func (t *table) buildDupes() {
	t.dupPos = map[*item]int{}
	var docs []textsim.Doc
	for _, it := range t.items {
		if liveShard(it) {
			t.dupPos[it] = len(docs)
			t.dupItems = append(t.dupItems, it)
			docs = append(docs, dupDoc(it))
		}
	}
	t.dupes = textsim.NewDupes(docs)
}

// duplicateOf flags a live shard that likely duplicates another live shard
// (the detector the gardener and `strata new shard` use). distinct_from on
// either side records a reviewed non-duplicate and silences the pair.
func (t *table) duplicateOf(it *item, opt Options) []finding.Finding {
	sev, ok := StageSeverity(RuleDupCandidate, opt.Stage, opt.Scope.ownAt(opt.Stage, it.file.Rel))
	if !ok || !liveShard(it) {
		return nil
	}
	t.dupesOnce.Do(t.buildDupes)
	var out []finding.Finding
	for _, m := range t.dupes.Similar(t.dupes.Doc(t.dupPos[it])) {
		other := t.dupItems[m.Index]
		var why []string
		if m.TitleDice > 0 {
			why = append(why, fmt.Sprintf("title Dice %.2f", m.TitleDice))
		}
		if m.BodyJaccard > 0 {
			why = append(why, fmt.Sprintf("body MinHash %.2f", m.BodyJaccard))
		}
		out = append(out, finding.Finding{
			Rule: RuleDupCandidate, Severity: sev, File: it.file.Rel, Line: 1, Col: 1,
			Message: fmt.Sprintf("likely duplicate of %q (%s; %s)", other.id, other.file.Rel, strings.Join(why, ", ")),
			FixHint: "merge them into one shard (one owner per fact), or record the review: `" + schema.KeyDistinctFrom + ": [" + other.id + "]`",
		})
	}
	return out
}

// buildTags counts, per lowercase tag, the shards and playbooks using it.
func (t *table) buildTags() {
	t.tagUse = map[string]int{}
	for _, it := range t.items {
		if it.doc == nil || (it.file.Kind != corpus.Shard && it.file.Kind != corpus.Playbook) {
			continue
		}
		for _, tag := range uniqueTags(it) {
			t.tagUse[tag]++
		}
	}
}

func uniqueTags(it *item) []string {
	var out []string
	for _, tag := range it.meta.Strings(schema.KeyTags) {
		if tag = strings.ToLower(strings.TrimSpace(tag)); tag != "" && !slices.Contains(out, tag) {
			out = append(out, tag)
		}
	}
	return out
}

// newTags flags a shard's tags that no other shard or playbook uses and the
// vocabulary does not list, suggesting the nearest existing tags.
func (t *table) newTags(it *item, opt Options) []finding.Finding {
	if it.file.Kind != corpus.Shard || it.file.Archived {
		return nil
	}
	sev, ok := StageSeverity(RuleTagNew, opt.Stage, opt.Scope.ownAt(opt.Stage, it.file.Rel))
	if !ok {
		return nil
	}
	t.tagsOnce.Do(t.buildTags)
	line, col := it.meta.Pos(schema.KeyTags)
	var out []finding.Finding
	for _, tag := range uniqueTags(it) {
		if t.tagUse[tag] > 1 || opt.vocab[tag] {
			continue
		}
		msg := fmt.Sprintf("tag %q is used by no other shard or playbook and is not in %s", tag, VocabularyFile)
		if near := t.nearestTags(tag, opt.vocab); len(near) > 0 {
			msg += "; nearest: " + strings.Join(near, ", ")
		}
		out = append(out, finding.Finding{
			Rule: RuleTagNew, Severity: sev, File: it.file.Rel, Line: max(line, 1), Col: max(col, 1), Message: msg,
			FixHint: "reuse an existing tag, or add it to " + VocabularyFile + " if it is meant to be new",
		})
	}
	return out
}

// nearestTags returns up to nearTags existing tags most similar to tag
// (trigram Dice over the padded tag), best first.
func (t *table) nearestTags(tag string, vocab map[string]bool) []string {
	type scored struct {
		tag string
		d   float64
	}
	q := textsim.Trigrams(" " + tag + " ")
	seen := map[string]bool{tag: true}
	var all []scored
	consider := func(c string) {
		if seen[c] {
			return
		}
		seen[c] = true
		if d := textsim.Dice(q, textsim.Trigrams(" "+c+" ")); d >= nearDice {
			all = append(all, scored{c, d})
		}
	}
	for c := range t.tagUse {
		consider(c)
	}
	for c := range vocab {
		consider(c)
	}
	slices.SortFunc(all, func(a, b scored) int {
		if a.d != b.d {
			if a.d > b.d {
				return -1
			}
			return 1
		}
		return strings.Compare(a.tag, b.tag)
	})
	out := make([]string, 0, nearTags)
	for i := 0; i < len(all) && i < nearTags; i++ {
		out = append(out, all[i].tag)
	}
	return out
}
