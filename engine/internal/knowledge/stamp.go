package knowledge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/doc"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/srcref"
)

// StampInput selects the shards whose file sources get a content hash
// (`strata sources stamp`, docs/spec/02-knowledge.md §2.1).
type StampInput struct {
	IDs         []string
	Sources     []string // with IDs: only the sources whose ref is one of these (exact text)
	All         bool     // every live shard; skips sources that have already drifted
	MissingOnly bool     // leave sources that already carry a hash alone
	KeepDates   bool     // do not set `at` to today
}

// Reasons a source is not stamped.
const (
	SkipNotFile      = "not-file"     // url, session, commit…: no file to hash
	SkipUnresolvable = "unresolvable" // placeholder, free text, a glob that matches nothing
	SkipTooMany      = "too-many"     // a glob or brace list of more than srcref.MaxSetFiles files
	SkipMissing      = "missing"      // the cited file does not exist
	SkipDirectory    = "directory"    // a directory has no content hash
	SkipUnreadable   = "unreadable"   // read or git failure, unknown rev
	SkipVersioned    = "versioned"    // <name>@<semver>:<path>: a published version never changes
	SkipHasHash      = "has-hash"     // --missing-only
	SkipDrifted      = "drifted"      // --all: the file changed since the source was recorded
)

// StampSkip is one source that was not stamped.
type StampSkip struct {
	Shard  string `json:"shard"`
	Ref    string `json:"ref"`
	Reason string `json:"reason"`
}

// StampResult reports a stamp run.
type StampResult struct {
	Skipped   map[string]int `json:"skipped"` // reason → sources
	Written   []string       `json:"written"`
	Details   []StampSkip    `json:"details"`
	Shards    int            `json:"shards"`    // shards examined
	Stamped   int            `json:"stamped"`   // sources whose hash or at was written
	Unchanged int            `json:"unchanged"` // sources already carrying the current hash
}

func (r *StampResult) skip(shard, ref, reason string) {
	r.Skipped[reason]++
	r.Details = append(r.Details, StampSkip{Shard: shard, Ref: ref, Reason: reason})
}

// stampEdit is the new hash of one source and, unless "", its new at.
type stampEdit struct{ hash, at string }

// stamper carries one run's state.
type stamper struct {
	prober *srcref.Prober
	res    *StampResult
	root   string
	home   string
	today  string
	in     StampInput
}

// Stamp records the current content hash of each cited file in the
// selected shards' `kind: file` sources and, unless KeepDates, sets the
// source's `at` to today. It asserts "the shard matches these files as they
// are now", so it changes nothing else: `updated` and `verified_at` belong
// to whoever re-read the shard.
func (s *Store) Stamp(ctx context.Context, in StampInput) (*StampResult, error) {
	if in.All == (len(in.IDs) > 0) {
		return nil, fail.New(fail.Usage, "pass shard ids, or --all", "stamp needs shard ids or --all (not both)")
	}
	if in.All && len(in.Sources) > 0 {
		return nil, fail.New(fail.Usage, "name the shard that cites the source", "--source needs shard ids (not --all)")
	}
	lock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Unlock() }()
	files, err := s.stampTargets(in)
	if err != nil {
		return nil, err
	}
	if err := s.checkStampSources(files, in.Sources); err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	st := &stamper{
		prober: srcref.NewProber(), root: s.inst.Root, home: home, today: s.today(), in: in,
		res: &StampResult{Skipped: map[string]int{}, Written: []string{}, Details: []StampSkip{}},
	}
	for _, f := range files {
		if err := s.stampShard(ctx, f, st); err != nil {
			return nil, err
		}
	}
	slices.Sort(st.res.Written)
	return st.res, nil
}

// stampTargets resolves the input to shard files: the named ones, or with
// All every shard outside the archive.
func (s *Store) stampTargets(in StampInput) ([]corpus.File, error) {
	var out []corpus.File
	if !in.All {
		for _, id := range in.IDs {
			f, err := s.findShard(id)
			if err != nil {
				return nil, err
			}
			out = append(out, f)
		}
		return out, nil
	}
	fs, err := s.files()
	if err != nil {
		return nil, err
	}
	for _, f := range fs {
		if f.Kind == corpus.Shard && !f.Archived {
			out = append(out, f)
		}
	}
	return out, nil
}

// checkStampSources refuses a run that names a source none of the shards
// cite, before anything is written.
func (s *Store) checkStampSources(files []corpus.File, want []string) error {
	if len(want) == 0 {
		return nil
	}
	have := map[string]bool{}
	for _, f := range files {
		raw, err := s.readFile(f.Rel)
		if err != nil {
			return err
		}
		meta, err := metaOf(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", f.Rel, err)
		}
		v, _ := meta.Get("sources")
		list, _ := v.([]any)
		for _, it := range list {
			if m, ok := it.(map[string]any); ok {
				have[sourceRef(m)] = true
			}
		}
	}
	for _, w := range want {
		if !have[strings.TrimSpace(w)] {
			return fail.New(fail.Usage, "pass the source's ref exactly as the shard's frontmatter has it", "no source with ref %q in the given shards", w)
		}
	}
	return nil
}

func sourceRef(m map[string]any) string { return strings.TrimSpace(doc.Scalar(m["ref"])) }

// selected reports whether the run covers the source: every source, or
// with Sources only the named refs.
func (st *stamper) selected(m map[string]any) bool {
	if len(st.in.Sources) == 0 {
		return true
	}
	ref := sourceRef(m)
	return slices.ContainsFunc(st.in.Sources, func(w string) bool { return strings.TrimSpace(w) == ref })
}

func (s *Store) stampShard(ctx context.Context, f corpus.File, st *stamper) error {
	st.res.Shards++
	id := shardID(f.Rel)
	edits := map[int]stampEdit{}
	changed, err := s.edit(f.Rel, func(raw []byte) ([]byte, error) {
		meta, err := metaOf(raw)
		if err != nil {
			return nil, err
		}
		v, _ := meta.Get("sources")
		list, _ := v.([]any)
		for i, it := range list {
			m, ok := it.(map[string]any)
			if !ok || !st.selected(m) {
				continue
			}
			switch e, reason := st.source(ctx, m); {
			case reason != "":
				st.res.skip(id, doc.Scalar(m["ref"]), reason)
			case e == nil:
				st.res.Unchanged++
			default:
				edits[i] = *e
			}
		}
		if len(edits) == 0 {
			return raw, nil
		}
		return stampSources(raw, edits)
	})
	if err != nil {
		return err
	}
	if changed {
		st.res.Written = append(st.res.Written, f.Rel)
		st.res.Stamped += len(edits)
	}
	return nil
}

// source decides one source: a skip reason, nil (already current), or the
// edit to write.
func (st *stamper) source(ctx context.Context, m map[string]any) (*stampEdit, string) {
	if doc.Scalar(m["kind"]) != srcref.KindFile {
		return nil, SkipNotFile
	}
	have := doc.Scalar(m[keyHash])
	if !srcref.ValidHash(have) {
		have = ""
	}
	if st.in.MissingOnly && have != "" {
		return nil, SkipHasHash
	}
	at := dateOnly(doc.Scalar(m["at"]))
	c, changed, reason := st.read(ctx, doc.Scalar(m["ref"]), have, at)
	if reason == "" {
		reason = contentSkip(c)
	}
	if reason != "" {
		return nil, reason
	}
	if st.in.All && changed() {
		return nil, SkipDrifted
	}
	e := &stampEdit{hash: c.Hash}
	if !st.in.KeepDates && at != st.today {
		e.at = st.today
	}
	if e.hash == have && e.at == "" {
		return nil, ""
	}
	return e, ""
}

// read returns the content a source's ref names now, as one hash for a glob
// or brace list, and a check for whether it already changed since the source
// was recorded; or the reason the ref cannot be read.
func (st *stamper) read(ctx context.Context, raw, have, at string) (c srcref.Content, changed func() bool, reason string) {
	if srcref.IsPattern(raw) {
		set, err := st.prober.Expand(ctx, raw, st.root, st.home)
		switch {
		case errors.Is(err, srcref.ErrTooMany):
			return c, nil, SkipTooMany
		case err != nil:
			return c, nil, SkipUnresolvable
		}
		c = st.prober.SetContent(ctx, set)
		return c, func() bool { return st.setDrifted(ctx, set, have, at, c) }, ""
	}
	ref, ok := srcref.Parse(raw, st.root, st.home)
	switch {
	case !ok:
		return c, nil, SkipUnresolvable
	case ref.Versioned():
		return c, nil, SkipVersioned
	}
	ref = st.prober.Locate(ctx, ref) // the file the garden's drift check reads
	c = st.prober.Content(ctx, ref)
	return c, func() bool { return st.drifted(ctx, ref, have, at, c) }, ""
}

// setDrifted is drifted for a glob or brace list.
func (st *stamper) setDrifted(ctx context.Context, set srcref.Set, have, at string, c srcref.Content) bool {
	if have != "" {
		return !c.Matches(have)
	}
	if _, err := time.Parse(time.DateOnly, at); err != nil {
		return false
	}
	return st.prober.SetChanged(ctx, set, at).Via != ""
}

// contentSkip is why a cited file has no hash to record ("" = it has one).
func contentSkip(c srcref.Content) string {
	switch {
	case c.Missing:
		return SkipMissing
	case c.Dir:
		return SkipDirectory
	case c.Unresolved:
		return SkipUnreadable
	}
	return ""
}

// drifted reports whether the source's own evidence already says the file
// changed since it was recorded: its hash differs, or (no hash) the file
// changed on a later day than `at`. A bulk stamp must not bless such a
// source; it needs a re-read first.
func (st *stamper) drifted(ctx context.Context, ref srcref.Ref, have, at string, c srcref.Content) bool {
	if have != "" {
		return !c.Matches(have) && !st.prober.BodyUnchanged(ctx, ref, have, at)
	}
	if _, err := time.Parse(time.DateOnly, at); err != nil {
		return false
	}
	ch := st.prober.LastChange(ctx, ref)
	return !ch.Unresolved && ch.Date > at && !st.prober.BodyUnchanged(ctx, ref, "", at)
}

func shardID(rel string) string { return strings.TrimSuffix(path.Base(rel), ".md") }

// dateOnly cuts a date-time down to its YYYY-MM-DD prefix.
func dateOnly(s string) string {
	if len(s) > len(time.DateOnly) {
		return s[:len(time.DateOnly)]
	}
	return s
}
