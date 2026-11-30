package knowledge

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/hubs"
	"github.com/zbmowrey/strata/engine/internal/index"
)

// HubMarkers delimit the generated part of a hub; text above is preserved.
var HubMarkers = hubs.Markers

// GeneratedHeader marks fully generated markdown files (D-019).
const GeneratedHeader = hubs.GeneratedHeader

// Hubs regenerates knowledge/_hubs/hub-<domain>.md for every domain and the
// root index.md (filename stem == id, so links resolve in Obsidian too). It returns the paths it wrote (unchanged files are skipped).
func (s *Store) Hubs(ctx context.Context) ([]string, error) {
	l, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer func() { _ = l.Unlock() }()
	domains, err := s.collectShards(ctx)
	if err != nil {
		return nil, err
	}
	hubDir := path.Join(s.layout.Knowledge, hubs.Dir)
	existing, err := s.existingHubs(hubDir)
	if err != nil {
		return nil, err
	}
	var written []string
	for d := range existing {
		if _, ok := domains[d]; ok {
			continue
		}
		rel := path.Join(hubDir, hubs.FileName(d))
		removed, err := s.removeStubHub(rel, d)
		if err != nil {
			return nil, err
		}
		if removed {
			written = append(written, rel)
			continue
		}
		domains[d] = nil // keep hand-written hubs; their block becomes empty
	}
	names := make([]string, 0, len(domains))
	counts := map[string]int{}
	for d, list := range domains {
		names = append(names, d)
		counts[d] = len(list)
	}
	slices.Sort(names)
	summaries := map[string]string{}
	for _, d := range names {
		rel := path.Join(hubDir, hubs.FileName(d))
		changed, summary, err := s.writeHub(rel, d, domains[d])
		if err != nil {
			return written, err
		}
		summaries[d] = summary
		if changed {
			written = append(written, rel)
		}
	}
	changed, err := s.writeIfChanged(path.Join(hubDir, hubs.IndexName), hubs.Index(names, counts, summaries))
	if err != nil {
		return written, err
	}
	if changed {
		written = append(written, path.Join(hubDir, hubs.IndexName))
	}
	return written, nil
}

// RefreshHubs regenerates the hubs when any of the changed paths can affect
// them: a markdown file in the knowledge tree outside the hub, inbox and
// question directories (docs/spec/14 §5). It returns the hubs it wrote.
func (s *Store) RefreshHubs(ctx context.Context, changed []string) ([]string, error) {
	k := s.layout.Knowledge + "/"
	for _, c := range changed {
		rel, ok := strings.CutPrefix(c, k)
		if !ok || !strings.HasSuffix(rel, ".md") {
			continue
		}
		top, _, _ := strings.Cut(rel, "/")
		if top == hubs.Dir || top == "_inbox" || top == "_questions" || top == "_private" {
			continue
		}
		return s.Hubs(ctx)
	}
	return nil, nil
}

// collectShards groups active public shards by domain. It reads the index
// (refreshing it first), not the files: hubs are regenerated on every
// garden run, including the incremental SessionStart pass.
func (s *Store) collectShards(ctx context.Context) (map[string][]hubs.Entry, error) {
	ix, _, err := index.Open(ctx, s.inst, index.Options{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = ix.Close() }()
	k := s.layout.Knowledge + "/"
	rows, err := ix.DB().QueryContext(ctx, `SELECT src, status, summary, updated FROM docs
		WHERE kind = 'shard' AND private = 0 AND substr(src, 1, ?) = ? ORDER BY src`, len(k), k)
	if err != nil {
		return nil, fmt.Errorf("hubs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]hubs.Entry{}
	for rows.Next() {
		var src, status, summary, updated string
		if err := rows.Scan(&src, &status, &summary, &updated); err != nil {
			return nil, fmt.Errorf("hubs: %w", err)
		}
		rel := strings.TrimPrefix(src, k)
		domain, topic, ok := hubs.Listed(rel, status)
		if !ok {
			continue
		}
		out[domain] = append(out[domain], hubs.Entry{
			ID: strings.TrimSuffix(path.Base(rel), ".md"), Topic: topic, Summary: summary, Updated: updated,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("hubs: %w", err)
	}
	return out, nil
}

func (s *Store) existingHubs(dir string) (map[string]bool, error) {
	entries, err := os.ReadDir(s.abs(dir))
	if os.IsNotExist(err) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("hubs: %w", err)
	}
	out := map[string]bool{}
	for _, e := range entries {
		if d, ok := hubs.DomainOf(e.Name()); ok {
			out[d] = true
		}
	}
	return out, nil
}

func titleCase(s string) string { return hubs.TitleCase(s) }

// writeHub regenerates one hub, preserving frontmatter and intro.
func (s *Store) writeHub(rel, domain string, entries []hubs.Entry) (bool, string, error) {
	raw, err := os.ReadFile(s.abs(rel)) //nolint:gosec // G304: hub path inside the instance
	if err != nil && !os.IsNotExist(err) {
		return false, "", fmt.Errorf("hub %s: %w", rel, err)
	}
	out, summary := hubs.Domain(raw, domain, entries)
	if raw != nil && bytes.Equal(out, raw) {
		return false, summary, nil
	}
	return true, summary, s.writeFile(rel, out)
}

// removeStubHub deletes a hub whose domain has no shards left when the file,
// rendered with an empty block, is exactly the generated stub, with no hand-written frontmatter or intro, so
// emptied domains don't leave "0 shards" hubs behind (R-18). It reports
// whether it removed the file.
func (s *Store) removeStubHub(rel, domain string) (bool, error) {
	raw, err := os.ReadFile(s.abs(rel)) //nolint:gosec // G304: hub path inside the instance
	if err != nil {
		return false, fmt.Errorf("hub %s: %w", rel, err)
	}
	emptied, _ := hubs.Domain(raw, domain, nil)
	stub, _ := hubs.Domain(nil, domain, nil)
	if !bytes.Equal(emptied, stub) {
		return false, nil
	}
	if err := os.Remove(s.abs(rel)); err != nil {
		return false, fmt.Errorf("hub %s: %w", rel, err)
	}
	return true, nil
}

// writeIfChanged writes a generated file unless it already has that content.
func (s *Store) writeIfChanged(rel string, out []byte) (bool, error) {
	if old, err := os.ReadFile(s.abs(rel)); err == nil && bytes.Equal(old, out) { //nolint:gosec // G304: hub path inside the instance
		return false, nil
	}
	return true, s.writeFile(rel, out)
}
