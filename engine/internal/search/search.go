package search

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/embed"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/graph"
	"github.com/zbmowrey/strata/engine/internal/index"
)

// MaxLimit caps --limit; CandidatePool is the BM25 candidate set size used
// for normalization (docs/spec/03-search.md §4).
const (
	MaxLimit      = 200
	CandidatePool = 200
	fuzzyDiscount = 0.5
	synonymWeight = 0.7
	fuzzyMinSim   = 0.6
	staleFactor   = 0.85
)

// Request is a search request.
type Request struct {
	SuggestionPrefix string // Qualify suggested IDs for a remote store.
	ModulePreview    bool   // Limit loose matches and skip suggestions in automatic listings.
	Scope            Scope
	Synonyms         Synonyms
	Query            Query
	Raw              string
	// Activate is what, besides the query's own words, activates search
	// scopes (the zero value: the query words and filters only).
	Activate Activate
	Limit    int
	Explain  bool
	scopes   *scopeState // this request's scope activation (nil: no scopes)
	fusing   bool        // dense fusion follows: the scope factor acts on the fused score
}

// Explain is a hit's score breakdown.
type Explain struct {
	BM25     float64 `json:"bm25,omitempty"`
	Norm     float64 `json:"norm"`
	Synonym  float64 `json:"synonym,omitempty"`
	Fuzzy    float64 `json:"fuzzy,omitempty"`
	Relaxed  float64 `json:"relaxed,omitempty"`
	Status   float64 `json:"status"`
	Trust    float64 `json:"trust"`
	Stale    float64 `json:"stale"`
	KindMult float64 `json:"kind"`
	// Dense fusion (docs/spec/03-search.md §4 step 7): 1-based ranks in the
	// lexical and dense lists (0 = absent), the cosine and the fused RRF score.
	LexRank   int     `json:"lex_rank,omitempty"`
	DenseRank int     `json:"dense_rank,omitempty"`
	Cosine    float64 `json:"cosine,omitempty"`
	Fused     float64 `json:"fused,omitempty"`
	Exact     bool    `json:"exact,omitempty"`
	// Search scopes (docs/spec/03-search.md §4a), set on scope members only:
	// the factor on the final score (1 = not demoted) and why.
	Scope    float64 `json:"scope,omitempty"`
	ScopeWhy string  `json:"scope_why,omitempty"`
	// ProjectRank is the rank among the records of the projects the query
	// names (named.go; 0 = not in that list).
	ProjectRank int `json:"project_rank,omitempty"`
	// Reserved: the script that fits the query best, listed as an extra row
	// (scriptslot.go).
	Reserved bool `json:"reserved,omitempty"`
}

// Hit is one ranked result.
type Hit struct {
	Explain    *Explain `json:"explain,omitempty"`
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Type       string   `json:"type,omitempty"`
	Title      string   `json:"title"`
	Summary    string   `json:"summary,omitempty"`
	Path       string   `json:"path"`
	Status     string   `json:"status,omitempty"`
	Trust      string   `json:"trust,omitempty"`
	SideEffect string   `json:"side_effect,omitempty"`
	Updated    string   `json:"updated,omitempty"`
	Expires    string   `json:"expires,omitempty"`
	Score      float64  `json:"score"`
	Stale      bool     `json:"stale"`
	Expired    bool     `json:"expired,omitempty"` // past its expires date (de-ranked like deprecated)
	Proposed   bool     `json:"proposed,omitempty"`
	Exact      bool     `json:"exact,omitempty"`
	Via        string   `json:"via,omitempty"`    // with --also: the wording that found it first
	Module     string   `json:"module,omitempty"` // the module it comes from (--module)
	Scopes     []string `json:"scopes,omitempty"` // the search scopes the document belongs to
	// Drifted: a cited file's content no longer matches a source's recorded
	// hash; DriftedSources names those sources' refs (drift.go). Not ranked.
	Drifted        bool     `json:"drifted,omitempty"`
	DriftedSources []string `json:"drifted_sources,omitempty"`
	// Departures are the ids of live shards that break this one on purpose
	// (departures.go). Not ranked.
	Departures []string `json:"departures,omitempty"`
	rowid      int64
	relaxed    bool    // reached only through the relaxed (any-term) stage
	unfit      bool    // a script that does not fit the query (scriptslot.go)
	reserved   bool    // the picked script
	bm25       float64 // the raw lexical score (0 = not a lexical hit)
	raw        float64 // the lexical score before rounding and the scope factor
	rank       float64 // the final ranking key (scope factor applied)
	scopeMult  float64 // the scope factor (0 = not in any scope)
}

// Result is a search response.
type Result struct {
	Query       string   `json:"query"`
	Hits        []Hit    `json:"results"`
	Dense       *Dense   `json:"dense,omitempty"` // set when dense fusion ran
	Suggestions []string `json:"suggestions,omitempty"`
	Total       int      `json:"total"`
	MS          int64    `json:"ms"`
	Stale       int      `json:"stale"`
	Also        []string `json:"also,omitempty"` // the extra wordings merged in (--also)
	// QID is the query id the telemetry event of this search carries; a
	// later show is joined to the search by it. "" with telemetry off.
	QID string `json:"qid,omitempty"`
	// ActiveScopes are the search scopes the request activated; DemotedScopes
	// are inactive scopes that lost a top-3 place and have no hit listed.
	ActiveScopes  []string       `json:"active_scopes,omitempty"`
	DemotedScopes []DemotedScope `json:"demoted_scopes,omitempty"`
	// Groups are the stores of a --module or automatic (search.module_limit)
	// listing, in the order of Hits.
	Groups  []StoreGroup    `json:"groups,omitempty"`
	Skipped []SkippedModule `json:"skipped,omitempty"`
}

// SkippedModule records incomplete automatic coverage without provider paths.
type SkippedModule struct {
	Module string `json:"module"`
	Reason string `json:"reason"` // not_synced or unavailable
}

// StoreGroup is one store's part of such a listing.
type StoreGroup struct {
	Name  string `json:"name"`
	Label string `json:"label"` // a module's name, pinned commit and date
	Hits  int    `json:"hits"`
	Total int    `json:"total"`
}

// Searcher runs queries against one index.
type Searcher struct {
	ix  *index.Index
	emb embed.Embedder // nil: lexical only
	cfg config.Search
	// scopes are the compiled search scopes (nil: none configured).
	scopes *scopeSet
	// gateMinDF overrides relaxGateMinDF when > 0 (tests on small fixtures).
	gateMinDF int
	tx        *sql.Tx // the read transaction of this request (snapshot)
	// beforeRead, when set, runs before each read of the index (tests: commit
	// a refresh at a chosen point of a request).
	beforeRead func()
}

// New returns a Searcher over ix.
func New(ix *index.Index) *Searcher {
	cfg := ix.Instance().Config.Search
	return &Searcher{ix: ix, cfg: cfg, scopes: compileScopes(cfg)}
}

// db returns the request's snapshot, else the index connection (looked up per
// call: a rebuild replaces it).
func (s *Searcher) db() graph.Querier {
	if s.beforeRead != nil {
		s.beforeRead()
	}
	if s.tx != nil {
		return s.tx
	}
	return s.ix.DB()
}

// snapshot returns a Searcher that reads one committed state of the index,
// and the function that ends it. A request runs several statements joined by
// rowid, and re-indexing a file gives its documents new rowids: without one
// snapshot, a refresh between two statements drops the document (know R-16 S-1).
func (s *Searcher) snapshot(ctx context.Context) (*Searcher, func(), error) {
	tx, err := s.ix.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, fmt.Errorf("index snapshot: %w", err)
	}
	snap := *s
	snap.tx = tx
	return &snap, func() { _ = tx.Rollback() }, nil
}

// Search executes req against one snapshot of the index.
func (s *Searcher) Search(ctx context.Context, req Request) (*Result, error) {
	snap, done, err := s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	return snap.search(ctx, req)
}

func (s *Searcher) search(ctx context.Context, req Request) (*Result, error) {
	start := time.Now()
	if req.Limit <= 0 {
		req.Limit = s.cfg.DefaultLimit
	}
	if req.Limit > MaxLimit {
		return nil, fail.New(fail.Usage, fmt.Sprintf("use --limit ≤ %d", MaxLimit), "limit %d too large", req.Limit)
	}
	if req.Scope.Today.IsZero() {
		req.Scope.Today = time.Now()
	}
	w, err := buildWhere(req.Query.Filters, req.Scope)
	if err != nil {
		return nil, err
	}
	if _, _, neg := ftsExpr(req.Query, req.Synonyms); neg != "" {
		// Exclusions apply to every candidate source (lexical, exact, fuzzy).
		w.add("d.rowid NOT IN (SELECT rowid FROM docs_fts WHERE docs_fts MATCH ?)", neg)
	}
	if err := s.planDrive(ctx, w); err != nil {
		return nil, err
	}
	req.scopes = s.scopes.activate(req)
	hits, total, dense, err := s.ranked(ctx, req, w)
	if err != nil {
		return nil, err
	}
	res := &Result{Query: req.Raw, Dense: dense, ActiveScopes: req.scopes.activeNames(), DemotedScopes: req.scopes.hints(hits, req.Limit)}
	res.Total = max(total, len(hits))
	for _, h := range hits {
		if h.Stale {
			res.Stale++
		}
	}
	hits = cutListing(hits, req.Limit)
	s.markDrift(ctx, hits)
	s.markDepartures(ctx, hits)
	res.Hits = hits
	if len(hits) == 0 && !req.ModulePreview {
		res.Suggestions = s.suggest(ctx, req)
	}
	res.MS = time.Since(start).Milliseconds()
	return res, nil
}

// ranked returns the ordered hits (lexical, fused with dense when enabled)
// and the lexical match count.
func (s *Searcher) ranked(ctx context.Context, req Request, w *where) ([]Hit, int, *Dense, error) {
	text := s.denseQuery(req.Query)
	req.fusing = text != ""
	lreq := req
	if text != "" {
		// The lexical list fused with dense is its top DensePool (R-11 ran
		// lexical search at --limit 50, which also sets when relaxation runs).
		lreq.Limit = max(req.Limit, DensePool)
	}
	cands, total, err := s.collect(ctx, lreq, w)
	if err != nil {
		return nil, 0, nil, err
	}
	hits, err := s.hydrate(ctx, cands, w, req)
	if req.ModulePreview {
		tokens := queryTokens(req.Query)
		hits = slices.DeleteFunc(hits, func(h Hit) bool { return h.relaxed && !h.Exact && !previewMatch(h, tokens) })
	}
	if err != nil || text == "" {
		return hits, total, nil, err
	}
	hits, dense, err := s.fuse(ctx, req, w, text, hits)
	return hits, total, dense, err
}

// previewMatch keeps an any-term fallback only when the listing itself
// explains the match. Body-only matches still qualify for full AND queries.
func previewMatch(h Hit, tokens []string) bool {
	title := scopeTokens(h.ID + " " + h.Title)
	summary := scopeTokens(h.Summary)
	seen := map[string]bool{}
	matches := 0
	for _, word := range tokens {
		if len(word) < 4 || seen[word] {
			continue
		}
		switch word {
		case "what", "where", "when", "which", "that", "this", "there", "from", "with", "have", "should", "would", "could", "about", "after", "before", "does", "your", "into", "them", "their", "will", "some", "then", "only", "other", "these", "they":
			continue
		}
		seen[word] = true
		if slices.Contains(title, word) || slices.Contains(summary, word) {
			matches++
		}
	}
	return matches >= 2 || matches == 1 && len(seen) == 1
}

// candidate is a document with its raw signals.
type candidate struct {
	bm25    float64
	norm    float64
	fuzzy   float64
	synonym float64
	relaxed bool // matched only the relaxed (any-term) query
	exact   bool
}

// collect gathers exact, lexical and fuzzy candidates keyed by rowid.
func (s *Searcher) collect(ctx context.Context, req Request, w *where) (map[int64]*candidate, int, error) {
	cands := map[int64]*candidate{}
	expr, orig := s.expressions(&req)
	total, err := s.lexical(ctx, expr, w, cands)
	if err != nil {
		return nil, 0, err
	}
	if expr != orig && len(cands) > 0 {
		if err := s.discountSynonyms(ctx, orig, cands); err != nil {
			return nil, 0, err
		}
	}
	if len(cands) < req.Limit {
		if err := s.relax(ctx, req, w, cands); err != nil {
			return nil, 0, err
		}
	}
	if err := s.exact(ctx, req.Query, w, cands); err != nil {
		return nil, 0, err
	}
	if !req.ModulePreview && expr != "" && s.wantFuzzy(ctx, req, len(cands)) {
		if err := s.fuzzy(ctx, req.Query, w, cands); err != nil {
			return nil, 0, err
		}
	}
	return cands, total, nil
}

// wantFuzzy decides whether the typo stage runs. By default it runs when the
// strict and relaxed stages found fewer than the limit, or a word has no
// index hit. With FuzzyRanked it runs only for a missing word: the
// short-result case then fills from bm25-ordered lexical hits instead of
// near-name matches cut by document id (know R-16 S-4).
func (s *Searcher) wantFuzzy(ctx context.Context, req Request, n int) bool {
	if s.cfg.FuzzyRanked {
		return s.anyTokenMissing(ctx, req.Query)
	}
	return n < req.Limit || s.anyTokenMissing(ctx, req.Query)
}

// expressions applies the query rewrites (phrase synonyms) to req and
// returns the expanded and original FTS expressions (with tag constraints).
func (s *Searcher) expressions(req *Request) (expr, orig string) {
	if s.cfg.PhraseSynonyms && len(req.Synonyms) > 0 {
		req.Query = mergePhrases(req.Query, req.Synonyms)
	}
	expr, orig, _ = ftsExpr(req.Query, req.Synonyms)
	return expr, orig
}

// lexical runs the BM25 query (or, with no positive terms, a filter-only
// listing) and returns the total match count.
func (s *Searcher) lexical(ctx context.Context, expr string, w *where, cands map[int64]*candidate) (int, error) {
	q, count, args := lexicalSQL(expr, w, s.weights())
	before := len(cands)
	if err := s.scoreInto(ctx, q, args, cands); err != nil {
		return 0, err
	}
	if n := len(cands) - before; s.cfg.SkipCounts && n < CandidatePool {
		// The scored query is the count query with a LIMIT it did not reach.
		return n, nil
	}
	var total int
	if err := s.db().QueryRowContext(ctx, count, args...).Scan(&total); err != nil {
		return 0, fmt.Errorf("search count: %w", err)
	}
	return total, nil
}

// lexicalSQL builds the scored candidate query, the count query and their
// shared arguments.
func lexicalSQL(expr string, w *where, weights string) (q, count string, args []any) {
	args = append([]any{}, w.args...)
	if expr == "" {
		q = "SELECT d.rowid, 0 FROM docs d WHERE " + w.SQL() + " ORDER BY d.updated DESC, d.id LIMIT " + strconv.Itoa(CandidatePool)
		return q, "SELECT count(*) FROM docs d WHERE " + w.SQL(), args
	}
	from, join, fargs := w.from("docs_fts")
	q = "SELECT d.rowid, bm25(docs_fts, " + weights + ") AS s FROM " + from + " WHERE " + join + "docs_fts MATCH ? AND " + w.SQL() + " ORDER BY s, d.id LIMIT " + strconv.Itoa(CandidatePool)
	count = "SELECT count(*) FROM " + from + " WHERE " + join + "docs_fts MATCH ? AND " + w.SQL()
	return q, count, append(append(fargs, expr), args...)
}

// scoreInto runs a scored candidate query into cands, normalizing each bm25
// by the best one.
func (s *Searcher) scoreInto(ctx context.Context, q string, args []any, cands map[int64]*candidate) error {
	rows, err := s.db().QueryContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("search: %w", err)
	}
	defer func() { _ = rows.Close() }()
	best := 0.0
	var order []int64
	for rows.Next() {
		var id int64
		var score float64
		if err := rows.Scan(&id, &score); err != nil {
			return fmt.Errorf("search: %w", err)
		}
		cands[id] = &candidate{bm25: score, norm: 1}
		order = append(order, id)
		best = math.Min(best, score)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("search: %w", err)
	}
	if best < 0 {
		for _, id := range order {
			cands[id].norm = cands[id].bm25 / best
		}
	}
	return nil
}

func (s *Searcher) weights() string {
	ws := make([]string, 0, len(index.FTSColumns))
	for _, c := range index.FTSColumns {
		v, ok := s.cfg.Weights[c]
		if !ok {
			v = config.Default().Search.Weights[c]
		}
		ws = append(ws, strconv.FormatFloat(v, 'f', -1, 64))
	}
	return strings.Join(ws, ", ")
}

// discountSynonyms marks candidates that only match through a synonym.
func (s *Searcher) discountSynonyms(ctx context.Context, orig string, cands map[int64]*candidate) error {
	ids := keys(cands)
	matched := map[int64]bool{}
	if orig != "" {
		rows, err := s.db().QueryContext(ctx, "SELECT rowid FROM docs_fts WHERE docs_fts MATCH ? AND rowid IN ("+int64List(ids)+")", orig)
		if err != nil {
			return fmt.Errorf("search synonyms: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return fmt.Errorf("search synonyms: %w", err)
			}
			matched[id] = true
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("search synonyms: %w", err)
		}
	}
	for _, id := range ids {
		if !matched[id] {
			cands[id].synonym = synonymWeight
		}
	}
	return nil
}

// exact applies the id/alias short-circuit.
func (s *Searcher) exact(ctx context.Context, q Query, w *where, cands map[int64]*candidate) error {
	pos := q.Positive()
	if len(pos) != 1 || len(pos[0].Alts) != 1 || len(q.Groups) != 1 {
		return nil
	}
	text := strings.ToLower(pos[0].Alts[0].Text)
	args := append([]any{text, text}, w.args...)
	rows, err := s.db().QueryContext(ctx, "SELECT d.rowid FROM docs d WHERE (lower(d.id) = ? OR d.rowid IN (SELECT doc FROM alias_owner WHERE alias = ?)) AND "+w.SQL(), args...)
	if err != nil {
		return fmt.Errorf("search exact: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return fmt.Errorf("search exact: %w", err)
		}
		c := cands[id]
		if c == nil {
			c = &candidate{norm: 1}
			cands[id] = c
		}
		c.exact = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("search exact: %w", err)
	}
	return nil
}

// hydrate loads candidate rows, applies multipliers and sorts.
func (s *Searcher) hydrate(ctx context.Context, cands map[int64]*candidate, w *where, req Request) ([]Hit, error) {
	if len(cands) == 0 {
		return nil, nil
	}
	today := req.Scope.Today.Format(time.DateOnly)
	q := "SELECT d.rowid, d.id, d.kind, d.type, d.status, d.trust, d.title, d.summary, d.path, d.updated, d.side_effect, d.topic, " + ExpiresSQL + ", " + StaleSQL +
		" FROM docs d WHERE d.rowid IN (" + int64List(keys(cands)) + ") AND " + w.SQL()
	rows, err := s.db().QueryContext(ctx, q, append([]any{today}, w.args...)...)
	if err != nil {
		return nil, fmt.Errorf("search hydrate: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var hits []Hit
	for rows.Next() {
		var h Hit
		var typ, status, trust, summary, updated, side, topic, expires sql.NullString
		if err := rows.Scan(&h.rowid, &h.ID, &h.Kind, &typ, &status, &trust, &h.Title, &summary, &h.Path, &updated, &side, &topic, &expires, &h.Stale); err != nil {
			return nil, fmt.Errorf("search hydrate: %w", err)
		}
		h.Type, h.Status, h.Trust, h.Summary, h.Updated, h.SideEffect = typ.String, status.String, trust.String, summary.String, updated.String, side.String
		h.Expires, h.Expired = expires.String, Expired(expires.String, req.Scope.Today)
		if !w.matchPath(h.Path) {
			continue
		}
		c := cands[h.rowid]
		s.score(&h, c, req.Explain)
		req.scopes.apply(&h, topic.String, req.fusing)
		h.relaxed, h.bm25 = c.relaxed, c.bm25
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search hydrate: %w", err)
	}
	slices.SortFunc(hits, func(a, b Hit) int {
		return cmp.Or(boolCmp(b.Exact, a.Exact), cmp.Compare(b.Score, a.Score), cmp.Compare(b.Updated, a.Updated), cmp.Compare(a.ID, b.ID))
	})
	return hits, nil
}

func boolCmp(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

var (
	statusMult = map[string]float64{"active": 1.0, "draft": 0.8, "deprecated": 0.5, "superseded": 0.3}
	trustMult  = map[string]float64{"user-stated": 1.15, "verified": 1.1, "observed": 1.0, "inferred": 0.9}
)

// score combines the lexical/fuzzy signal with the multipliers.
func (s *Searcher) score(h *Hit, c *candidate, explain bool) {
	e := &Explain{BM25: round(c.bm25, 4), Norm: round(c.norm, 4), Status: statusOf(h), Trust: mult(trustMult, h.Trust), Stale: 1, KindMult: 1, Exact: c.exact}
	if v, ok := s.cfg.KindBoost[h.Kind]; ok {
		e.KindMult = v
	} else if v, ok := config.Default().Search.KindBoost[h.Kind]; ok {
		e.KindMult = v
	}
	if h.Stale {
		e.Stale = staleFactor
	}
	base := c.norm
	if c.bm25 == 0 && c.fuzzy > 0 {
		base = 0
	}
	if c.synonym > 0 {
		e.Synonym = c.synonym
		base *= c.synonym
	}
	if c.relaxed {
		e.Relaxed = relaxDiscount
		base *= relaxDiscount
	}
	if c.fuzzy > 0 {
		e.Fuzzy = round(c.fuzzy, 4)
		base = math.Max(base, fuzzyDiscount*c.fuzzy)
	}
	h.raw = base * e.Status * e.Trust * e.Stale * e.KindMult
	h.Score = round(h.raw, 2)
	h.Exact = c.exact
	if c.exact {
		h.Score = 1
	}
	h.Proposed = (h.Type == "decision" || h.Type == "standard") && h.Kind == "shard" && h.Trust != "user-stated" && h.Trust != fVerified
	if explain {
		h.Explain = e
	}
}

// statusOf is the status multiplier; an expired claim ranks no higher than
// a deprecated one.
func statusOf(h *Hit) float64 {
	m := mult(statusMult, h.Status)
	if h.Expired {
		m = math.Min(m, statusMult["deprecated"])
	}
	return m
}

func mult(m map[string]float64, k string) float64 {
	if v, ok := m[k]; ok {
		return v
	}
	return 1
}

func round(v float64, places int) float64 {
	p := math.Pow(10, float64(places))
	return math.Round(v*p) / p
}

func keys(m map[int64]*candidate) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func int64List(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	if len(parts) == 0 {
		return "NULL"
	}
	return strings.Join(parts, ",")
}

// ftsExpr builds the FTS5 MATCH expressions: expanded (with synonyms),
// original (without), and the negated part.
func ftsExpr(q Query, syn Synonyms) (expanded, original, negated string) {
	var exp, orig, neg []string
	for _, g := range q.Groups {
		var e, o []string
		for _, t := range g.Alts {
			ft := ftsTerm(t)
			if ft == "" {
				continue
			}
			o = append(o, ft)
			e = append(e, ft)
			if !t.Phrase && !t.Prefix {
				for _, alt := range syn[strings.ToLower(t.Text)] {
					e = append(e, ftsTerm(Term{Text: alt}))
				}
			}
		}
		if len(o) == 0 {
			continue
		}
		if g.Neg {
			neg = append(neg, "("+strings.Join(o, " OR ")+")")
			continue
		}
		exp = append(exp, "("+strings.Join(e, " OR ")+")")
		orig = append(orig, "("+strings.Join(o, " OR ")+")")
	}
	return strings.Join(exp, " AND "), strings.Join(orig, " AND "), strings.Join(neg, " OR ")
}

// ftsTerm quotes a term for FTS5 ("" for terms with no indexable characters).
func ftsTerm(t Term) string {
	if strings.IndexFunc(t.Text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) < 0 {
		return ""
	}
	q := `"` + strings.ReplaceAll(t.Text, `"`, `""`) + `"`
	if t.Prefix {
		q += "*"
	}
	return q
}
