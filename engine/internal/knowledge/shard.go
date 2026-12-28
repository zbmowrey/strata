package knowledge

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/hubs"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/schema"
	"github.com/zbmowrey/strata/engine/internal/textsim"
)

// NewShardInput describes a shard to scaffold.
type NewShardInput struct {
	Path    string // <domain>/<topic>/<id>
	Type    string
	Title   string
	Summary string
	// Body, when set, replaces the template's opening claim placeholder
	// (`strata file --new` prefills the inbox item's text).
	Body string
	// Sources is a rendered sources value (a YAML list); "" writes none.
	Sources string
	// Tags follow the domain tag.
	Tags []string
	// DistinctFrom records reviewed non-duplicates (distinct_from).
	DistinctFrom []string
	// Force creates the shard despite likely duplicates.
	Force bool
}

// Candidate is a likely duplicate of a shard being created.
type Candidate struct {
	ID          string  `json:"id"`
	Path        string  `json:"path"`
	Title       string  `json:"title"`
	TitleDice   float64 `json:"title_dice,omitempty"`
	BodyJaccard float64 `json:"body_jaccard,omitempty"`
	Cosine      float64 `json:"cosine,omitempty"` // embedding similarity (dense signal)
	// Related marks a neighbour below the duplicate threshold: listed for the
	// writer to check (`[dupes] dense_advisory`), it never blocks a create.
	Related bool `json:"related,omitempty"`
}

// RelatedMax is how many related shards a create lists (know R-53 measured
// the 5 nearest).
const RelatedMax = 5

// Describe renders the candidate's id, path and matching score.
func (c Candidate) Describe() string {
	var why []string
	if c.TitleDice > 0 {
		why = append(why, fmt.Sprintf("title Dice %.2f", c.TitleDice))
	}
	if c.BodyJaccard > 0 {
		why = append(why, fmt.Sprintf("body MinHash %.2f", c.BodyJaccard))
	}
	if c.Cosine > 0 {
		why = append(why, fmt.Sprintf("embedding cosine %.2f", c.Cosine))
	}
	return c.ID + "  " + c.Path + "  " + strings.Join(why, ", ")
}

// DuplicateError reports likely duplicates that block a create.
type DuplicateError struct{ Candidates []Candidate }

func (e *DuplicateError) Error() string {
	ids := make([]string, len(e.Candidates))
	for i, c := range e.Candidates {
		ids[i] = c.ID
	}
	return "likely duplicate of " + strings.Join(ids, ", ")
}

// dupHint is the fix for a blocked create.
const dupHint = "extend the existing shard instead (one owner per fact), or pass --distinct-from <id> after review, or --force"

// NewShard scaffolds a shard from its type template and returns its
// instance-relative path with the likely duplicates it was created despite
// (--force), followed by the related shards it lists without blocking
// (Candidate.Related). Likely duplicates not covered by DistinctFrom block it
// with a *DuplicateError (fail.Blocking) unless Force is set (docs/spec/14 §4).
func (s *Store) NewShard(in NewShardInput) (string, []Candidate, error) {
	return s.newShard(in, nil)
}

func (s *Store) newShard(in NewShardInput, item *inboxItem) (string, []Candidate, error) {
	cands, err := s.shardCandidates(in)
	if err != nil {
		return "", cands, err
	}
	title := in.Title
	if title == "" {
		title = titlePlaceholder(s.inst.Config.Knowledge)
	}
	summary := in.Summary
	if summary == "" {
		summary = summaryPlaceholder(s.inst.Config.Knowledge)
	}
	body, err := s.Template(in.Type)
	if err != nil {
		return "", nil, err
	}
	lock, err := s.lockInbox()
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = lock.Unlock() }()
	parts, id, err := s.checkNewShard(in)
	if err != nil {
		return "", nil, err
	}
	if item != nil {
		if err := fsutil.CheckSnapshot(s.abs(item.rel), item.raw, item.info); err != nil {
			return "", nil, err
		}
	}
	rel := path.Join(s.layout.Knowledge, strings.Join(parts, "/")) + ".md"
	if _, err := os.Stat(s.abs(rel)); err == nil {
		return "", nil, fail.New(fail.Usage, "", "%s already exists", rel)
	}
	content := s.shardFrontmatter(id, title, summary, in, parts[0]) + bodyBudget(prefill(body, in.Body), s.inst.Config.Knowledge)
	if err := fsutil.CreateAtomic(s.abs(rel), []byte(content), 0o644); err != nil {
		return "", nil, fmt.Errorf("new shard: %w", err)
	}
	if item != nil {
		if err := s.removeItem(item); err != nil {
			return "", nil, fmt.Errorf("created %s but inbox cleanup failed: %w", rel, err)
		}
	}
	return rel, cands, nil
}

// Check likely duplicates without holding the writer lock. Publication
// must repeat the ID lookup after this potentially expensive scan.
func (s *Store) shardCandidates(in NewShardInput) ([]Candidate, error) {
	_, id, err := s.checkNewShard(in)
	if err != nil {
		return nil, err
	}
	q := textsim.Doc{ID: id, Title: in.Title, Summary: in.Summary, Body: in.Body, Distinct: in.DistinctFrom}
	if q.Title == "" {
		q.Title = strings.ReplaceAll(id, "-", " ")
	}
	cands, related, err := s.similar(q)
	if err != nil {
		return nil, err
	}
	if len(cands) > 0 && !in.Force {
		return append(cands, related...), fail.Wrap(fail.Blocking, dupHint, &DuplicateError{Candidates: cands})
	}
	return append(cands, related...), nil
}

// checkNewShard validates the path, id, type and distinct_from ids.
func (s *Store) checkNewShard(in NewShardInput) (parts []string, id string, err error) {
	parts = strings.Split(strings.Trim(in.Path, "/"), "/")
	if len(parts) < 3 {
		return nil, "", fail.New(fail.Usage, "use <domain>/<topic>/<id>, e.g. testing/pytest/fixture-teardown", "bad shard path %q", in.Path)
	}
	dir := s.layout.Knowledge
	for _, p := range parts[:len(parts)-1] {
		if p == "" || strings.HasPrefix(p, "_") || strings.HasPrefix(p, ".") {
			return nil, "", fail.New(fail.Usage, "domains and topics are plain names (no _ or . prefix)", "bad shard path %q", in.Path)
		}
		dir = path.Join(dir, p)
		if s.layout.SkipsDir(dir) {
			return nil, "", fail.New(fail.Usage, "choose a different directory", "bad shard path %q: the corpus skips directory %q", in.Path, dir)
		}
	}
	id = parts[len(parts)-1]
	if err := validID(id); err != nil {
		return nil, "", err
	}
	if !slices.Contains(schema.Types, in.Type) {
		return nil, "", fail.New(fail.Usage, "types: "+strings.Join(schema.Types, ", "), "unknown type %q", in.Type)
	}
	if err := s.checkShardIDs(parts[0], id); err != nil {
		return nil, "", err
	}
	for _, d := range in.DistinctFrom {
		if _, err := s.findShard(d); err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, "", fail.New(fail.Usage, "name the reviewed shard by its id", "--distinct-from %q: no such shard", d)
			}
			return nil, "", err
		}
	}
	return parts, id, nil
}

func (s *Store) checkShardIDs(domain, id string) error {
	owners, err := s.reservedIDs()
	if err != nil {
		return err
	}
	if rel, taken := owners[id]; taken {
		return fail.New(fail.Usage, "ids are globally unique; pick another or edit "+rel, "id %q already exists", id)
	}
	// Filing in a new domain also creates its hub on regeneration.
	hub := hubs.FileName(domain)
	hubID := strings.TrimSuffix(hub, ".md")
	if id == hubID {
		return fail.New(fail.Usage, "pick another shard id", "id %q is reserved for the domain hub", id)
	}
	if rel, taken := owners[hubID]; taken {
		// A legacy alias may shadow an existing hub. Only reserve new names.
		if fi, err := os.Stat(s.abs(path.Join(s.layout.Knowledge, hubs.Dir, hub))); err == nil && fi.Mode().IsRegular() {
			return nil
		}
		return fail.New(fail.Usage, "choose another domain or resolve the conflict", "hub id %q already used by %s", hubID, rel)
	}
	return nil
}

// shardFrontmatter renders a new shard's frontmatter: status active and
// trust inferred; the placeholder and orphan rules, not a draft status,
// make the session finish it (docs/spec/14 §4).
func (s *Store) shardFrontmatter(id, title, summary string, in NewShardInput, domain string) string {
	tags := []string{domain}
	for _, t := range in.Tags {
		tags = appendUnique(tags, t)
	}
	today := s.today()
	var b strings.Builder
	b.WriteString("---\nid: " + id + "\ntitle: " + Value(title) + "\nsummary: " + Value(summary) + "\ntype: " + in.Type + "\n")
	b.WriteString("tags: " + Value(tags) + "\nstatus: active\ntrust: inferred\ncreated: " + today + "\nupdated: " + today + "\n")
	if in.Sources != "" {
		b.WriteString("sources: " + in.Sources + "\n")
	}
	if len(in.DistinctFrom) > 0 {
		b.WriteString(schema.KeyDistinctFrom + ": " + Value(in.DistinctFrom) + "\n")
	}
	b.WriteString("---\n")
	return b.String()
}

// Similar returns the live public shards that q likely duplicates (the
// dup/candidate detector, textsim.Dupes), sorted by id. With WithDense, q is
// embedded and shards whose stored embedding is within the threshold match too.
func (s *Store) Similar(q textsim.Doc) ([]Candidate, error) {
	dups, _, err := s.similar(q)
	return dups, err
}

// similar returns the likely duplicates of q (Similar) and, with a dense
// advisory floor, the related shards: the RelatedMax nearest stored
// embeddings at or above the floor that are neither likely duplicates nor
// recorded in q's distinct_from, nearest first. Negation does not exclude a
// related shard: a contradicting twin is worth reading before writing.
func (s *Store) similar(q textsim.Doc) (dups, related []Candidate, err error) {
	recs, err := index.Scan(s.inst)
	if err != nil {
		return nil, nil, err
	}
	var live []*index.Record
	docs := make([]textsim.Doc, 0, len(recs))
	for i := range recs {
		if r := &recs[i]; r.LiveShard() {
			live = append(live, r)
			d := r.DupDoc()
			if s.dense != nil {
				d.Vec = s.dense.Vectors[r.ID]
			}
			docs = append(docs, d)
		}
	}
	threshold, advisory := 0.0, 0.0
	if s.dense != nil && len(s.dense.Vectors) > 0 && (s.dense.Threshold > 0 || s.dense.Advisory > 0) {
		threshold, advisory = s.dense.Threshold, s.dense.Advisory
		// The recipe stored vectors use (index.VectorText): title, summary and
		// aliases, then the body.
		q.Vec = s.dense.Embed(strings.Join([]string{q.Title, q.Summary, strings.Join(q.Aliases, " ")}, " ") + "\n" + q.Body)
	}
	var out []Candidate
	for _, m := range textsim.NewDupes(docs).WithDense(threshold).Similar(q) {
		r := live[m.Index]
		out = append(out, Candidate{ID: r.ID, Path: r.Src, Title: r.Title, TitleDice: round2(m.TitleDice), BodyJaccard: round2(m.BodyJaccard), Cosine: round2(m.Cosine)})
	}
	slices.SortFunc(out, func(a, b Candidate) int { return strings.Compare(a.ID, b.ID) })
	return out, relatedTo(q, docs, live, out, advisory), nil
}

// relatedTo lists the nearest embeddings to q at or above floor (0 = none),
// leaving out the likely duplicates dups and q's distinct_from.
func relatedTo(q textsim.Doc, docs []textsim.Doc, live []*index.Record, dups []Candidate, floor float64) []Candidate {
	if floor <= 0 || len(q.Vec) == 0 {
		return nil
	}
	skip := func(id string) bool {
		return id == q.ID || slices.Contains(q.Distinct, id) || slices.ContainsFunc(dups, func(c Candidate) bool { return c.ID == id })
	}
	var out []Candidate
	for i, d := range docs {
		if len(d.Vec) != len(q.Vec) || skip(d.ID) {
			continue
		}
		if c := float64(embed.Cosine(q.Vec, d.Vec)); c >= floor {
			out = append(out, Candidate{ID: d.ID, Path: live[i].Src, Title: live[i].Title, Cosine: c, Related: true})
		}
	}
	slices.SortFunc(out, func(a, b Candidate) int { return cmp.Or(cmp.Compare(b.Cosine, a.Cosine), strings.Compare(a.ID, b.ID)) })
	out = out[:min(RelatedMax, len(out))]
	for i := range out {
		out[i].Cosine = round2(out[i].Cosine)
	}
	return out
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

func contains(list []string, v string) bool { return slices.Contains(list, v) }
