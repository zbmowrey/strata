package knowledge

import (
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/doc"
	"github.com/zbmowrey/strata/engine/internal/schema"
)

// Writing a stamp: the sources block is edited in place, line by line, so
// every other byte of the file survives. The result is then re-parsed and
// compared with what was intended; a block the line editor cannot handle
// (a flow list, comments, multi-line scalars) is re-rendered as a block
// list of flow maps instead, which is also checked.

const (
	keyHash = "hash"
	keyAt   = "at"
)

var errStamp = errors.New("could not rewrite sources; add the hash by hand")

var (
	itemStartRE = regexp.MustCompile(`^(\s*)- `)
	flowKeyRE   = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_-]*):\s*`)
	blockKeyRE  = regexp.MustCompile(`^(\s*(?:- )?)([A-Za-z_][A-Za-z0-9_-]*):(\s+)(.*)\n$`)
)

// stampSources applies edits (by index in the sources list) to raw.
func stampSources(raw []byte, edits map[int]stampEdit) ([]byte, error) {
	before, err := metaOf(raw)
	if err != nil {
		return nil, err
	}
	want, ok := stampedSources(before, edits)
	if !ok {
		return nil, errStamp
	}
	if block, err := doc.KeyBlock(raw, "sources"); err == nil {
		if lines, ok := editSourceLines(block, edits, len(want)); ok {
			out, err := doc.SetBlock(raw, "sources", strings.Join(lines, ""), schema.ShardKeys)
			if err == nil && stampApplied(before, out, want) {
				return out, nil
			}
		}
	}
	var b strings.Builder
	b.WriteString("sources:\n")
	for _, m := range want {
		b.WriteString("  - " + renderSource(m) + "\n")
	}
	out, err := doc.SetBlock(raw, "sources", b.String(), schema.ShardKeys)
	if err != nil {
		return nil, err
	}
	if !stampApplied(before, out, want) {
		return nil, errStamp
	}
	return out, nil
}

// stampedSources is the sources list as it must read after the edits.
func stampedSources(meta *doc.Meta, edits map[int]stampEdit) ([]map[string]any, bool) {
	v, _ := meta.Get("sources")
	list, _ := v.([]any)
	out := make([]map[string]any, 0, len(list))
	for i, it := range list {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, false
		}
		c := make(map[string]any, len(m)+1)
		for k, val := range m {
			c[k] = val
		}
		if e, ok := edits[i]; ok {
			c[keyHash] = e.hash
			if e.at != "" {
				c[keyAt] = e.at
			}
		}
		out = append(out, c)
	}
	return out, true
}

// stampApplied reports whether out parses to the same frontmatter as
// before, except that its sources read as want.
func stampApplied(before *doc.Meta, out []byte, want []map[string]any) bool {
	after, err := metaOf(out)
	if err != nil || !slices.Equal(before.Keys(), after.Keys()) {
		return false
	}
	for _, k := range before.Keys() {
		a, _ := before.Get(k)
		b, _ := after.Get(k)
		if k != "sources" && !reflect.DeepEqual(a, b) {
			return false
		}
	}
	v, _ := after.Get("sources")
	got, _ := v.([]any)
	if len(got) != len(want) {
		return false
	}
	for i, it := range got {
		m, ok := it.(map[string]any)
		if !ok || !sameSource(m, want[i]) {
			return false
		}
	}
	return true
}

func sameSource(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		w, ok := b[k]
		if !ok || doc.Scalar(v) != doc.Scalar(w) {
			return false
		}
	}
	return true
}

// editSourceLines edits a block-style sources list in place. ok is false
// when the block is not one list item per source in a form it understands.
func editSourceLines(block []string, edits map[int]stampEdit, n int) ([]string, bool) {
	if len(block) < 2 || strings.TrimSpace(block[0]) != "sources:" {
		return nil, false
	}
	items, indent, ok := splitItems(block[1:])
	if !ok || len(items) != n {
		return nil, false
	}
	out := []string{block[0]}
	for i, item := range items {
		if e, has := edits[i]; has {
			if item, ok = editItem(item, indent, e); !ok {
				return nil, false
			}
		}
		out = append(out, item...)
	}
	return out, true
}

// splitItems groups the lines under `sources:` by list item.
func splitItems(lines []string) (items [][]string, indent string, ok bool) {
	for _, l := range lines {
		m := itemStartRE.FindStringSubmatch(l)
		switch {
		case len(m) > 1 && (len(items) == 0 || m[1] == indent):
			indent = m[1]
			items = append(items, []string{l})
		case len(items) == 0:
			return nil, "", false
		default:
			items[len(items)-1] = append(items[len(items)-1], l)
		}
	}
	return items, indent, len(items) > 0
}

// editItem edits one list item: a one-line flow map, or a block map.
func editItem(item []string, indent string, e stampEdit) ([]string, bool) {
	body := len(item)
	for body > 0 && strings.TrimSpace(item[body-1]) == "" {
		body--
	}
	if body == 1 {
		if t := strings.TrimSpace(item[0][len(indent)+2:]); strings.HasPrefix(t, "{") && strings.HasSuffix(t, "}") {
			line, ok := editFlowItem(item[0], e)
			return append([]string{line}, item[1:]...), ok
		}
	}
	edited, ok := editBlockItem(item[:body], len(indent)+2, e)
	return append(edited, item[body:]...), ok
}

// flowField is one `key: value` of a flow map; [vs, ve) spans the value.
type flowField struct {
	key    string
	vs, ve int
}

// flowScan walks the inside of a one-line flow map.
type flowScan struct {
	inner  string
	fields []flowField
	start  int // of the current field
	depth  int // of nested [ ] and { }
	quote  byte
}

// add records the field in inner[s.start:end].
func (s *flowScan) add(end int) bool {
	seg := s.inner[s.start:end]
	m := flowKeyRE.FindStringSubmatch(seg)
	if len(m) < 2 {
		return false
	}
	s.fields = append(s.fields, flowField{key: m[1], vs: s.start + len(m[0]), ve: s.start + len(strings.TrimRight(seg, " \t"))})
	s.start = end + 1
	return true
}

// quoted consumes position i inside a quoted scalar and returns the next
// position to read: an escape (\x in double quotes, ” in single) is two bytes.
func (s *flowScan) quoted(i int) int {
	c := s.inner[i]
	escaped := s.quote == '"' && c == '\\'
	doubled := s.quote == '\'' && c == '\'' && i+1 < len(s.inner) && s.inner[i+1] == '\''
	switch {
	case escaped || doubled:
		return i + 2
	case c == s.quote:
		s.quote = 0
	}
	return i + 1
}

// plain consumes position i outside quotes; false on a malformed field.
func (s *flowScan) plain(i int) bool {
	switch c := s.inner[i]; {
	case (c == '"' || c == '\'') && tokenStart(s.inner, i):
		s.quote = c
	case c == '[' || c == '{':
		s.depth++
	case c == ']' || c == '}':
		s.depth--
	case c == ',' && s.depth == 0:
		return s.add(i)
	}
	return true
}

// flowFields splits the inside of a one-line flow map into its fields,
// honouring quotes and nested brackets.
func flowFields(inner string) ([]flowField, bool) {
	s := &flowScan{inner: inner}
	for i := 0; i < len(inner); {
		if s.quote != 0 {
			i = s.quoted(i)
			continue
		}
		if !s.plain(i) {
			return nil, false
		}
		i++
	}
	if s.quote != 0 || s.depth != 0 || !s.add(len(inner)) {
		return nil, false
	}
	return s.fields, true
}

// tokenStart reports whether position i begins a value or key (so a quote
// there opens a quoted scalar instead of sitting inside a plain one).
func tokenStart(s string, i int) bool {
	t := strings.TrimRight(s[:i], " \t")
	return t == "" || strings.ContainsRune(":,[{", rune(t[len(t)-1]))
}

// values are the rendered frontmatter values an edit writes, by key.
func (e stampEdit) values() map[string]string {
	set := map[string]string{keyHash: Value(e.hash)}
	if e.at != "" {
		set[keyAt] = e.at
	}
	return set
}

// editFlowItem sets hash (and at) in a `- { … }` line.
func editFlowItem(line string, e stampEdit) (string, bool) {
	open, closing := strings.Index(line, "{"), strings.LastIndex(line, "}")
	inner := line[open+1 : closing]
	fields, ok := flowFields(inner)
	if !ok {
		return "", false
	}
	set := e.values()
	end := len(strings.TrimRight(inner, " \t"))
	var tail strings.Builder
	for _, k := range []string{keyAt, keyHash} {
		if v, ok := set[k]; ok && !slices.ContainsFunc(fields, func(f flowField) bool { return f.key == k }) {
			tail.WriteString(", " + k + ": " + v)
		}
	}
	inner = inner[:end] + tail.String() + inner[end:]
	for i := len(fields) - 1; i >= 0; i-- {
		if v, ok := set[fields[i].key]; ok {
			inner = inner[:fields[i].vs] + v + inner[fields[i].ve:]
		}
	}
	return line[:open+1] + inner + line[closing:], true
}

// editBlockItem sets hash (and at) in a block map item, whose keys sit at
// column pad (the first after "- ").
func editBlockItem(lines []string, pad int, e stampEdit) ([]string, bool) {
	set := e.values()
	out := make([]string, 0, len(lines)+2)
	for _, l := range lines {
		m := blockKeyRE.FindStringSubmatch(l)
		if len(m) < 5 || len(m[1]) != pad {
			return nil, false
		}
		if v, ok := set[m[2]]; ok {
			if strings.Contains(m[4], "#") {
				return nil, false
			}
			l = m[1] + m[2] + ":" + m[3] + v + "\n"
			delete(set, m[2])
		}
		out = append(out, l)
	}
	for _, k := range []string{keyAt, keyHash} {
		if v, ok := set[k]; ok {
			out = append(out, strings.Repeat(" ", pad)+k+": "+v+"\n")
		}
	}
	return out, true
}
