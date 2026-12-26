package knowledge

import (
	"maps"
	"slices"

	"github.com/zbmowrey/strata/engine/internal/doc"
)

// renameSources rewrites each sources entry whose ref is exactly oldRel, the
// path of a renamed shard, to newRel. Like renameDeparture it changes only
// those characters, so the entry's hash, date, comments and quoting stay. A
// ref that holds more than the path (a line, an anchor, an annotation, a
// revision) is left as written.
func renameSources(raw []byte, oldRel, newRel string) []byte {
	d, err := doc.Parse("", raw)
	if err != nil || d.Meta == nil {
		return raw // lint reports a note that does not parse
	}
	want := d.Meta.Map()
	list, _ := want["sources"].([]any)
	for i, it := range list {
		src, ok := it.(map[string]any)
		if !ok || src["ref"] != oldRel {
			continue
		}
		renamed := maps.Clone(src)
		renamed["ref"] = newRel
		list = slices.Clone(list)
		list[i] = renamed
		want["sources"] = list
		raw = replaceOne(raw, d.Frontmatter, oldRel, newRel, want)
		if d, err = doc.Parse("", raw); err != nil || d.Meta == nil {
			return raw
		}
	}
	return raw
}
