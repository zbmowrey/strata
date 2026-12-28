package knowledge

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/doc"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/schema"
)

// Filing outcomes (docs/spec/14 §3).
const (
	FileInto  = "into"
	FileNew   = "new"
	FileDefer = "defer"
	FileDrop  = "drop"
)

// FileInput files one inbox item. Exactly one outcome is set: Into, New.Path,
// Defer or Drop.
type FileInput struct {
	Item     string // instance-relative inbox path
	Into     string // merge: the shard the item's content went into
	NoteOnly bool   // --into without having edited the shard: record its sources only
	// Own lists the knowledge paths the session wrote (its hook state, else
	// the uncommitted files); --into requires the shard among them.
	Own   []string
	New   NewShardInput // --new: create the shard at New.Path
	Defer string        // the reason the item waits for the gardener
	Drop  string        // the reason the item is not worth keeping
}

// FileResult reports what filing changed.
type FileResult struct {
	Outcome    string      `json:"outcome"`
	Item       string      `json:"item"`
	Shard      string      `json:"shard,omitempty"`
	Written    []string    `json:"written"`
	Removed    []string    `json:"removed"`
	Candidates []Candidate `json:"candidates,omitempty"` // likely duplicates a --force create went past, then the related shards a create listed ("related": true)
}

// inboxItem is a parsed inbox file.
type inboxItem struct {
	info os.FileInfo
	meta *doc.Meta
	rel  string
	text string
	raw  []byte
}

// File files an inbox item: merges it into a shard the session edited
// (--into), creates a shard from it (--new), defers it with a reason, or
// drops it with a reason (logged to telemetry). Hubs are the caller's to
// refresh from Written.
func (s *Store) File(in FileInput) (*FileResult, []Candidate, error) {
	outcome, err := fileOutcome(in)
	if err != nil {
		return nil, nil, err
	}
	// Recover interrupted claims before reading. New releases the lock
	// for duplicate search and revalidates the snapshot at publication.
	lock, err := s.lockInbox()
	if err != nil {
		return nil, nil, err
	}
	item, err := s.readInbox(in.Item)
	if outcome == FileNew {
		_ = lock.Unlock()
	} else {
		defer func() { _ = lock.Unlock() }()
	}
	if err != nil {
		return nil, nil, err
	}
	res := &FileResult{Outcome: outcome, Item: item.rel, Written: []string{}, Removed: []string{}}
	var cands []Candidate
	switch outcome {
	case FileInto:
		err = s.fileInto(item, in, res)
	case FileNew:
		cands, err = s.fileNew(item, in.New, res)
	case FileDefer:
		err = s.fileDefer(item, in.Defer, res)
	default:
		res.Removed = append(res.Removed, item.rel)
		err = s.removeItem(item)
	}
	if err != nil {
		return nil, cands, err
	}
	res.Candidates = cands
	fields := map[string]any{"outcome": outcome, "type": item.meta.String("type")}
	if outcome == FileDrop {
		fields["reason"] = in.Drop
	}
	_ = s.tel.Emit("file", fields)
	return res, cands, nil
}

// fileOutcome checks that exactly one outcome is chosen and returns it.
func fileOutcome(in FileInput) (string, error) {
	var set []string
	for name, v := range map[string]string{FileInto: in.Into, FileNew: in.New.Path, FileDefer: in.Defer, FileDrop: in.Drop} {
		if strings.TrimSpace(v) != "" {
			set = append(set, name)
		}
	}
	const usage = `strata file <item> --into <id> | --new <domain>/<topic>/<id> | --defer "<reason>" | --drop "<reason>"`
	switch {
	case len(set) != 1:
		return "", fail.New(fail.Usage, usage, "choose exactly one outcome for the item")
	case in.NoteOnly && set[0] != FileInto:
		return "", fail.New(fail.Usage, usage, "--note-only applies to --into")
	}
	return set[0], nil
}

// readInbox loads an inbox item by its instance-relative path.
func (s *Store) readInbox(rel string) (*inboxItem, error) {
	rel = path.Clean(strings.TrimPrefix(rel, "./"))
	dir := path.Join(s.layout.Knowledge, "_inbox") + "/"
	if !strings.HasPrefix(rel, dir) || path.Ext(rel) != ".md" {
		return nil, fail.New(fail.Usage, "pass the path `strata capture` printed, e.g. "+dir+"20261107-120000-x.md", "%s is not an inbox item", rel)
	}
	f, err := os.Open(s.abs(rel))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fail.New(fail.Partial, "list the inbox with `strata search kind:inbox`", "inbox item %s does not exist", rel)
	}
	if err != nil {
		return nil, fmt.Errorf("file: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat inbox: %w", err)
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read inbox: %w", err)
	}
	d, err := doc.Parse(rel, raw)
	if err != nil {
		return nil, fail.Wrap(fail.Usage, "fix the item's frontmatter", fmt.Errorf("%s: %w", rel, err))
	}
	return &inboxItem{info: info, meta: d.Meta, rel: rel, raw: raw, text: strings.TrimSpace(string(d.Body()))}, nil
}

// fileInto appends the item's sources to the shard, bumps its updated
// date and deletes the item.
func (s *Store) fileInto(item *inboxItem, in FileInput, res *FileResult) error {
	f, err := s.findShard(in.Into)
	if err != nil {
		return err
	}
	if f.Archived {
		return fail.New(fail.Usage, "file into a live shard", "shard %q is archived", in.Into)
	}
	if !in.NoteOnly && !slices.Contains(in.Own, f.Rel) {
		return fail.New(fail.Usage, "merge the item's content into "+f.Rel+" first (the shard joins this session's own work), or pass --note-only to record only its sources",
			"--into %s: the shard was not edited in this session", in.Into)
	}
	sources := itemSources(item.meta)
	raw, err := s.readFile(f.Rel)
	if err != nil {
		return err
	}
	out, err := appendSources(raw, sources)
	if err != nil {
		return fmt.Errorf("%s: %w", f.Rel, err)
	}
	out, err = SetKey(out, "updated", s.today())
	if err != nil {
		return fmt.Errorf("%s: %w", f.Rel, err)
	}
	if bytes.Equal(raw, out) {
		err = fsutil.CheckSnapshot(s.abs(f.Rel), raw, nil)
	} else {
		err = fsutil.ReplaceChecked(s.abs(f.Rel), raw, out, nil)
	}
	if err != nil {
		return err
	}
	res.Shard = in.Into
	res.Written = append(res.Written, f.Rel)
	res.Removed = append(res.Removed, item.rel)
	return s.removeItem(item)
}

// fileNew creates a shard from the type template, prefilled with the
// item's text, sources and tags, and deletes the item.
func (s *Store) fileNew(item *inboxItem, in NewShardInput, res *FileResult) ([]Candidate, error) {
	if in.Type == "" {
		in.Type = item.meta.String("type")
	}
	if in.Type == "" {
		in.Type = "fact"
	}
	in.Body = item.text
	in.Tags = append(item.meta.Strings(schema.KeyTags), in.Tags...)
	if srcs := itemSources(item.meta); len(srcs) > 0 {
		rendered := make([]string, len(srcs))
		for i, m := range srcs {
			rendered[i] = renderSource(m)
		}
		in.Sources = "[" + strings.Join(rendered, ", ") + "]"
	}
	rel, cands, err := s.newShard(in, item)
	var dup *DuplicateError
	if errors.As(err, &dup) {
		id := dup.Candidates[0].ID
		return cands, fail.Wrap(fail.Blocking, "merge the item into it instead (edit "+id+", then `strata file "+item.rel+" --into "+id+"`), or pass --distinct-from "+id+" after review, or --force", dup)
	}
	if err != nil {
		return cands, err
	}
	res.Shard = strings.TrimSuffix(path.Base(rel), ".md")
	res.Written = append(res.Written, rel)
	res.Removed = append(res.Removed, item.rel)
	return cands, nil
}

// fileDefer records why the item waits for the gardener.
func (s *Store) fileDefer(item *inboxItem, reason string, res *FileResult) error {
	out, err := doc.SetKey(item.raw, schema.KeyDeferred, Value(strings.TrimSpace(reason)), schema.InboxKeys)
	if err != nil {
		return fmt.Errorf("%s: %w", item.rel, err)
	}
	res.Written = append(res.Written, item.rel)
	return fsutil.ReplaceChecked(s.abs(item.rel), item.raw, out, item.info)
}

func (s *Store) removeItem(item *inboxItem) error {
	return fsutil.RemoveChecked(s.abs(item.rel), item.raw, item.info)
}

// itemSources returns the item's well-formed sources (kind and ref set).
func itemSources(meta *doc.Meta) []map[string]any {
	v, _ := meta.Get("sources")
	list, _ := v.([]any)
	var out []map[string]any
	for _, x := range list {
		if m, ok := x.(map[string]any); ok && doc.Scalar(m["kind"]) != "" && doc.Scalar(m["ref"]) != "" {
			out = append(out, m)
		}
	}
	return out
}

// renderSource renders one source as a flow map: kind, ref and at first,
// then any other keys in sorted order.
func renderSource(m map[string]any) string {
	keys := []string{"kind", "ref", "at"}
	var rest []string
	for k := range m {
		if !slices.Contains(keys, k) {
			rest = append(rest, k)
		}
	}
	slices.Sort(rest)
	var parts []string
	for _, k := range append(keys, rest...) {
		if v, ok := m[k]; ok && v != nil {
			parts = append(parts, k+": "+Value(doc.Scalar(v)))
		}
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

func sourceKey(m map[string]any) string { return doc.Scalar(m["kind"]) + "\x00" + doc.Scalar(m["ref"]) }

// appendSources adds the sources a shard does not list yet (same kind and
// ref). A block list keeps its lines and gains new ones; a flow list or a
// missing key becomes a block list.
func appendSources(raw []byte, add []map[string]any) ([]byte, error) {
	meta, err := metaOf(raw)
	if err != nil {
		return nil, err
	}
	existing := itemSources(meta)
	have := map[string]bool{}
	for _, m := range existing {
		have[sourceKey(m)] = true
	}
	var lines []string
	for _, m := range add {
		if k := sourceKey(m); !have[k] {
			have[k] = true
			lines = append(lines, "  - "+renderSource(m)+"\n")
		}
	}
	if len(lines) == 0 {
		return raw, nil
	}
	block, err := doc.KeyBlock(raw, "sources")
	if err != nil {
		return nil, err
	}
	if len(block) > 0 && strings.TrimSpace(block[0]) == "sources:" {
		return doc.SetBlock(raw, "sources", strings.Join(block, "")+strings.Join(lines, ""), schema.ShardKeys)
	}
	var prior []string
	for _, m := range existing {
		prior = append(prior, "  - "+renderSource(m)+"\n")
	}
	return doc.SetBlock(raw, "sources", "sources:\n"+strings.Join(prior, "")+strings.Join(lines, ""), schema.ShardKeys)
}
