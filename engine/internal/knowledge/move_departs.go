package knowledge

import (
	"bytes"
	"reflect"

	"github.com/zbmowrey/strata/engine/internal/doc"
	"github.com/zbmowrey/strata/engine/internal/schema"
)

// renameDeparture renames the departs_from entry oldID to newID in place, so
// the order, comments, quoting and values of the mapping stay as written.
// Each place the frontmatter spells oldID is tried until the result parses to
// the same frontmatter with only that entry renamed: a comment, a value or a
// longer id that holds the text fails that test. raw is returned unchanged
// when there is no such entry, or when newID is an entry already (a second
// one would be a duplicate key; lint reports the old id).
func renameDeparture(raw []byte, oldID, newID string) []byte {
	d, err := doc.Parse("", raw)
	if err != nil || d.Meta == nil {
		return raw // lint reports a note that does not parse
	}
	want := d.Meta.Map()
	entries, _ := want[schema.KeyDepartsFrom].(map[string]any)
	entry, named := entries[oldID]
	if _, taken := entries[newID]; !named || taken {
		return raw
	}
	renamed := map[string]any{newID: entry}
	for id, e := range entries {
		if id != oldID {
			renamed[id] = e
		}
	}
	want[schema.KeyDepartsFrom] = renamed

	end := bytes.Index(raw, d.Frontmatter) + len(d.Frontmatter)
	for at := 0; ; at++ {
		i := bytes.Index(raw[at:end], []byte(oldID))
		if i < 0 {
			return raw
		}
		at += i
		out := bytes.Join([][]byte{raw[:at], raw[at+len(oldID):]}, []byte(newID))
		if m, err := metaOf(out); err == nil && reflect.DeepEqual(m.Map(), want) {
			return out
		}
	}
}
