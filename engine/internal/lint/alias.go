package lint

import (
	"fmt"
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/schema"
)

// RuleAliasShared flags an alias that more than one document declares
// (docs/spec/02-knowledge.md §2.1). Always a warning: the index resolves a
// shared alias deterministically (alias_owner), but usually to the wrong
// document for some of the readers who use it.
const RuleAliasShared = "alias/shared"

// aliasKinds are the kinds whose aliases the index resolves and lint can
// name by id.
var aliasKinds = []corpus.Kind{corpus.Shard, corpus.Hub, corpus.Question, corpus.Script, corpus.Playbook}

// aliasKeys returns an item's distinct alias keys (schema.AliasKey) in
// declaration order.
func aliasKeys(it *item) []string {
	if it.id == "" || it.meta == nil || !slices.Contains(aliasKinds, it.file.Kind) {
		return nil
	}
	var out []string
	for _, a := range it.meta.Strings(schema.KeyAliases) {
		if k := schema.AliasKey(a); k != "" && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// indexAliases fills the alias declarations and the lowercase id table.
func (t *table) indexAliases() {
	t.aliasDecl, t.lowerIDs = map[string][]*item{}, map[string][]*item{}
	for _, it := range t.items {
		if it.id == "" || !slices.Contains(aliasKinds, it.file.Kind) {
			continue
		}
		low := strings.ToLower(it.id)
		t.lowerIDs[low] = append(t.lowerIDs[low], it)
		for _, k := range aliasKeys(it) {
			t.aliasDecl[k] = append(t.aliasDecl[k], it)
		}
	}
}

// ownerBefore orders documents as alias_owner does: best kind, then id.
func ownerBefore(a, b *item) int {
	if ra, rb := corpus.OwnerRank(a.file.Kind), corpus.OwnerRank(b.file.Kind); ra != rb {
		return ra - rb
	}
	return strings.Compare(a.id, b.id)
}

// aliasOwner returns the document an alias key resolves to, as the index's
// alias_owner view and show resolution pick it: a document whose id is the
// key first, then the best declarer. exact reports the first case.
func (t *table) aliasOwner(key string) (owner *item, exact bool) {
	if ids := t.lowerIDs[key]; len(ids) > 0 {
		return slices.MinFunc(ids, ownerBefore), true
	}
	return slices.MinFunc(t.aliasDecl[key], ownerBefore), false
}

// sharedAliases reports each alias of it that another document also
// declares, naming the other declarers and the document the alias resolves to.
func (t *table) sharedAliases(it *item) []finding.Finding {
	keys := aliasKeys(it)
	if len(keys) == 0 {
		return nil
	}
	line, col := it.meta.Pos(schema.KeyAliases)
	var out []finding.Finding
	for _, k := range keys {
		decl := t.aliasDecl[k]
		if len(decl) < 2 {
			continue
		}
		others := make([]string, 0, len(decl)-1)
		for _, o := range decl {
			if o != it {
				others = append(others, fmt.Sprintf("%q (%s)", o.id, o.file.Rel))
			}
		}
		owner, exact := t.aliasOwner(k)
		name := fmt.Sprintf("%q", owner.id)
		if owner == it {
			name = "this document"
		}
		why := "best kind, then lowest id"
		if exact {
			why = "its id"
		}
		out = append(out, finding.Finding{
			Rule: RuleAliasShared, Severity: finding.Warning, File: it.file.Rel, Line: max(line, 1), Col: max(col, 1),
			Message: fmt.Sprintf("alias %q is also declared by %s; it resolves to %s (%s)", k, strings.Join(others, ", "), name, why),
			FixHint: "keep the alias only on the one document the phrase names; remove it from the others",
		})
	}
	return out
}

// RuleAliasShadowed flags an alias hidden by another document's exact ID.
const RuleAliasShadowed = "alias/shadowed"

func (t *table) shadowedAliases(it *item) []finding.Finding {
	var out []finding.Finding
	for _, key := range aliasKeys(it) {
		for _, other := range t.lowerIDs[key] {
			if other == it {
				continue
			}
			line, col := it.meta.Pos(schema.KeyAliases)
			out = append(out, finding.Finding{
				Rule: RuleAliasShadowed, Severity: finding.Warning, File: it.file.Rel, Line: max(line, 1), Col: max(col, 1),
				Message: fmt.Sprintf("alias %q on %q is shadowed by the id of %s", key, it.id, other.file.Rel),
				FixHint: "check which document owns the name before renaming the conflicting id or removing the alias",
			})
		}
	}
	return out
}
