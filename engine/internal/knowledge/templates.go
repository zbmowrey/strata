package knowledge

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/doc"
	"github.com/zbmowrey/strata/engine/internal/schema"
)

// TemplateDir holds an instance's template overrides, one <type>.md per
// shard type or playbook.md (docs/spec/14 §4).
const TemplateDir = ".strata/templates/shard"

// PlaybookTemplate names the playbook template.
const PlaybookTemplate = "playbook"

//go:embed templates/*.md
var builtinTemplates embed.FS

// RequiredSections are the H2 sections a type's body must have
// (docs/spec/02-knowledge.md §4); a template override must keep them.
var RequiredSections = map[string][]string{
	"gotcha":   {"Symptom", "Cause", "Fix"},
	"decision": {"Context", "Decision", "Alternatives", "Consequences"},
	"standard": {"Rule", "Rationale", "Enforcement"},
}

// Placeholders for the frontmatter a template cannot hold.
const (
	TitlePlaceholder   = schema.FillMarker + " title, ≤ 80 chars -->"
	SummaryPlaceholder = schema.FillMarker + " one-line summary shown in search results, ≤ 160 chars -->"
)

// TemplateNames lists every template: the shard types and playbook.
func TemplateNames() []string { return append(slices.Clone(schema.Types), PlaybookTemplate) }

// BuiltinTemplate returns the engine's template body for name.
func BuiltinTemplate(name string) (string, bool) {
	b, err := builtinTemplates.ReadFile("templates/" + name + ".md")
	if err != nil {
		return "", false
	}
	return string(b), true
}

// Template returns the body template for name: the instance override in
// TemplateDir when present, else the built-in.
func (s *Store) Template(name string) (string, error) {
	b, err := os.ReadFile(s.inst.Path(path.Join(TemplateDir, name+".md")))
	switch {
	case err == nil:
		return string(b), nil
	case !errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("template %s: %w", name, err)
	}
	body, ok := BuiltinTemplate(name)
	if !ok {
		return "", fmt.Errorf("template %s: no built-in template", name)
	}
	return body, nil
}

// CheckTemplate lists what is wrong with a template body for name: an
// unknown name, frontmatter (the engine writes it), a missing required
// section, or no fill marker (shard/placeholder could not hold an
// unfinished shard).
func CheckTemplate(name, body string) []string {
	if !slices.Contains(TemplateNames(), name) {
		return []string{"no such type (use one of: " + strings.Join(TemplateNames(), ", ") + ")"}
	}
	if strings.TrimSpace(body) == "" {
		return []string{"is empty"}
	}
	var out []string
	if strings.HasPrefix(body, "---") {
		out = append(out, "starts with frontmatter; a template is the body only (strata writes the frontmatter)")
	}
	d, err := doc.Parse(name+".md", []byte(body))
	if err != nil {
		return append(out, "does not parse: "+err.Error())
	}
	for _, sec := range RequiredSections[name] {
		if _, ok := d.Section(sec); !ok {
			out = append(out, "lacks the required section ## "+sec)
		}
	}
	if !strings.Contains(body, schema.FillMarker) {
		out = append(out, "has no "+schema.FillMarker+" … --> marker, so shard/placeholder cannot hold an unfinished shard")
	}
	return out
}

// TemplateProblems checks the instance's template overrides, keyed by
// instance-relative path (sorted); a missing directory has none.
func (s *Store) TemplateProblems() (map[string][]string, error) {
	out := map[string][]string{}
	entries, err := os.ReadDir(s.inst.Path(TemplateDir))
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("templates: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		rel := path.Join(TemplateDir, e.Name())
		b, err := os.ReadFile(s.inst.Path(rel))
		if err != nil {
			return nil, fmt.Errorf("templates: %w", err)
		}
		out[rel] = CheckTemplate(strings.TrimSuffix(e.Name(), ".md"), string(b))
	}
	return out, nil
}

// prefill puts text in place of the template's opening paragraph when that
// paragraph is a fill marker (the claim), else before the template.
func prefill(body, text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return body
	}
	lines := strings.Split(body, "\n")
	first := 0
	for first < len(lines) && strings.TrimSpace(lines[first]) == "" {
		first++
	}
	if first == len(lines) || !strings.Contains(lines[first], schema.FillMarker) || strings.HasPrefix(lines[first], "#") {
		return text + "\n\n" + body
	}
	end := first
	for end < len(lines) && strings.TrimSpace(lines[end]) != "" {
		end++
	}
	return strings.Join(slices.Concat(lines[:first], []string{text}, lines[end:]), "\n")
}
