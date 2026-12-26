package search

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/zbmowrey/strata/engine/internal/config"
)

// Search scopes (docs/spec/03-search.md §4a): an instance declares sets of
// documents about one subject; a member ranks lower unless the request is
// about that subject. Not to be confused with Scope (the private/archived
// switches).

// Explicit scope names with their own meaning (Activate.Names).
const (
	ScopeAll  = "all"  // every scope is active: no demotion
	ScopeNone = "none" // no scope is active, whatever the query, cwd or filters say
)

// Activate is what, besides the query's own words and filters, activates
// search scopes for a request.
type Activate struct {
	// CWD is the caller's working directory (activates scopes whose repos
	// contain it).
	CWD string
	// Names are scopes named explicitly (--scope), ScopeAll or ScopeNone.
	// Names that are not configured are ignored.
	Names []string
	// Also holds the other wordings of the same question (--also): a scope
	// term in any wording activates the scope for all of them.
	Also []Query
}

// DemotedScope reports an inactive scope whose demotion cost it a top-3
// place and left none of its hits in the listing.
type DemotedScope struct {
	Name string `json:"name"`
	Hits int    `json:"hits"` // demoted candidates of the scope
}

// scopeDef is one compiled scope.
type scopeDef struct {
	topics   map[string]bool
	name     string
	paths    []pathGlob
	exempt   []pathGlob
	terms    [][]string // each term as normalized tokens
	termText []string   // the terms as configured
	repos    []string   // cleaned, and symlink-resolved when that differs
	repoText []string   // the configured repo for each entry of repos
	demote   float64
}

// pathGlob is a path glob; dir is set for the common `dir/**` form, which
// is matched as a prefix without running the glob.
type pathGlob struct {
	glob string
	dir  string
}

func compileGlobs(globs []string) []pathGlob {
	out := make([]pathGlob, 0, len(globs))
	for _, g := range globs {
		pg := pathGlob{glob: g}
		if dir, ok := strings.CutSuffix(g, "/**"); ok && dir != "" && !strings.ContainsAny(dir, `*?[{\`) {
			pg.dir = dir + "/"
		}
		out = append(out, pg)
	}
	return out
}

func matchAny(globs []pathGlob, p string) bool {
	for _, g := range globs {
		if g.dir != "" {
			if strings.HasPrefix(p, g.dir) {
				return true
			}
			continue
		}
		if ok, _ := doublestar.Match(g.glob, p); ok {
			return true
		}
	}
	return false
}

// scopeSet is an instance's compiled scopes (nil: none configured).
type scopeSet struct {
	defs []scopeDef
}

// compileScopes compiles cfg's scopes once per Searcher; nil when there are
// none, which keeps every scope code path off.
func compileScopes(cfg config.Search) *scopeSet {
	if len(cfg.Scopes) == 0 {
		return nil
	}
	set := &scopeSet{}
	for _, sc := range cfg.Scopes {
		d := scopeDef{name: sc.Name, paths: compileGlobs(sc.Paths), exempt: compileGlobs(sc.Exempt), topics: map[string]bool{}, demote: sc.Demote}
		if d.demote <= 0 {
			d.demote = cfg.ScopeDemote
		}
		for _, t := range sc.Topics {
			d.topics[t] = true
		}
		for _, t := range sc.Terms {
			if toks := scopeTokens(t); len(toks) > 0 {
				d.terms = append(d.terms, toks)
				d.termText = append(d.termText, t)
			}
		}
		for _, r := range sc.Repos {
			for _, dir := range resolvedDirs(ExpandHome(r)) {
				d.repos = append(d.repos, dir)
				d.repoText = append(d.repoText, r)
			}
		}
		set.defs = append(set.defs, d)
	}
	return set
}

// resolvedDirs returns p cleaned and, when it differs, with symlinks resolved.
func resolvedDirs(p string) []string {
	if p == "" {
		return nil
	}
	out := []string{filepath.Clean(p)}
	if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != out[0] {
		out = append(out, resolved)
	}
	return out
}

// scopeTokens normalizes text to the tokens scope terms are matched on:
// lowercase runs of letters and digits (the index tokenizer's split, so
// "yt-dlp" is the phrase yt dlp), with a plural -s folded.
func scopeTokens(text string) []string {
	toks := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, t := range toks {
		if len(t) > 3 && strings.HasSuffix(t, "s") && !strings.HasSuffix(t, "ss") {
			toks[i] = t[:len(t)-1]
		}
	}
	return toks
}

// queryTokens returns the positive, non-prefix words of q in order.
func queryTokens(q Query) []string {
	var out []string
	for _, g := range q.Groups {
		if g.Neg {
			continue
		}
		for _, t := range g.Alts {
			if !t.Prefix {
				out = append(out, scopeTokens(t.Text)...)
			}
		}
	}
	return out
}

// containsSeq reports whether seq occurs in toks as consecutive tokens.
func containsSeq(toks, seq []string) bool {
	for i := 0; i+len(seq) <= len(toks); i++ {
		if slices.Equal(toks[i:i+len(seq)], seq) {
			return true
		}
	}
	return false
}

// member reports whether a document belongs to the scope.
func (d *scopeDef) member(path, topic string) bool {
	if !d.topics[topic] && !matchAny(d.paths, path) {
		return false
	}
	return !matchAny(d.exempt, path)
}

// byTerm returns the configured term found in one of the wordings.
func (d *scopeDef) byTerm(wordings [][]string) string {
	for i, term := range d.terms {
		for _, toks := range wordings {
			if containsSeq(toks, term) {
				return fmt.Sprintf("term %q", d.termText[i])
			}
		}
	}
	return ""
}

// byCWD returns the configured repo that contains one of the caller's
// working-directory spellings.
func (d *scopeDef) byCWD(cwds []string) string {
	for i, repo := range d.repos {
		for _, cwd := range cwds {
			if rel, err := filepath.Rel(repo, cwd); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return "cwd in " + d.repoText[i]
			}
		}
	}
	return ""
}

// byFilter returns the filter that already restricts the query to the
// scope: a topic: filter on one of its topics, or a path: filter inside one
// of its directory globs. Demotion is moot then.
func (d *scopeDef) byFilter(fs []Filter) string {
	for _, f := range fs {
		if f.Neg {
			continue
		}
		if f.Key == fTopic && d.topics[f.Value] {
			return "filter topic:" + f.Value
		}
		if f.Key != fPath {
			continue
		}
		fixed := f.Value
		if i := strings.IndexAny(fixed, `*?[{\`); i >= 0 {
			fixed = fixed[:i]
		}
		for _, g := range d.paths {
			if g.dir != "" && strings.HasPrefix(fixed, g.dir) {
				return "filter path:" + f.Value
			}
		}
	}
	return ""
}

// scopeState is one request's activation: why[i] is why defs[i] is active
// ("" = inactive).
type scopeState struct {
	set *scopeSet
	why []string
}

// activate decides which scopes req activates. A nil set gives a nil state.
func (ss *scopeSet) activate(req Request) *scopeState {
	if ss == nil {
		return nil
	}
	st := &scopeState{set: ss, why: make([]string, len(ss.defs))}
	if slices.Contains(req.Activate.Names, ScopeNone) {
		return st
	}
	all := slices.Contains(req.Activate.Names, ScopeAll)
	wordings := [][]string{queryTokens(req.Query)}
	for _, q := range req.Activate.Also {
		wordings = append(wordings, queryTokens(q))
	}
	cwds := resolvedDirs(req.Activate.CWD)
	for i := range ss.defs {
		d := &ss.defs[i]
		switch {
		case all:
			st.why[i] = "--scope all"
		case slices.Contains(req.Activate.Names, d.name):
			st.why[i] = "--scope " + d.name
		default:
			st.why[i] = firstNonEmpty(d.byTerm(wordings), d.byCWD(cwds), d.byFilter(req.Query.Filters))
		}
	}
	return st
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// activeNames lists the active scopes in configuration order.
func (st *scopeState) activeNames() []string {
	if st == nil {
		return nil
	}
	var out []string
	for i, why := range st.why {
		if why != "" {
			out = append(out, st.set.defs[i].name)
		}
	}
	return out
}

// apply records h's scopes and its scope factor: 1 when one of its scopes
// is active or h is an exact id/alias match, else the gentlest demote among
// its scopes. The factor always acts on the final ranking score. Without
// dense fusion that is the lexical score, scaled here; when fusing, the
// lexical list keeps its own order and fuse scales the fused score, so the
// factor counts once either way.
func (st *scopeState) apply(h *Hit, topic string, fusing bool) {
	h.rank = h.raw
	if st == nil {
		return
	}
	mult, why := 0.0, ""
	for i := range st.set.defs {
		d := &st.set.defs[i]
		if !d.member(h.Path, topic) {
			continue
		}
		h.Scopes = append(h.Scopes, d.name)
		switch {
		case st.why[i] != "":
			if mult < 1 {
				mult, why = 1, d.name+" active: "+st.why[i]
			}
		case d.demote > mult:
			mult, why = d.demote, d.name+" inactive"
		}
	}
	if len(h.Scopes) == 0 {
		return
	}
	if h.Exact {
		mult, why = 1, "exact match"
	}
	h.scopeMult = mult
	if h.Explain != nil {
		h.Explain.Scope, h.Explain.ScopeWhy = mult, why
	}
	if !fusing {
		h.rank = h.raw * mult
		if !h.Exact {
			h.Score = round(h.rank, 2)
		}
	}
}

// hintTop is how high a demoted hit must have ranked, undemoted, for its
// scope to be reported.
const hintTop = 3

// hints reports each inactive scope that has no hit in the first limit of
// hits (the ranked candidates) although one of its demoted hits would have
// ranked in the top hintTop: the caller may have meant that scope.
func (st *scopeState) hints(hits []Hit, limit int) []DemotedScope {
	if st == nil || len(hits) < hintTop {
		return nil
	}
	bar := hits[hintTop-1].rank
	count, shown, lost := map[string]int{}, map[string]bool{}, map[string]bool{}
	for i := range hits {
		h := &hits[i]
		if h.scopeMult <= 0 || h.scopeMult >= 1 {
			continue
		}
		for _, name := range h.Scopes {
			count[name]++
			shown[name] = shown[name] || i < limit
			lost[name] = lost[name] || h.rank/h.scopeMult >= bar
		}
	}
	var out []DemotedScope
	for i := range st.set.defs {
		name := st.set.defs[i].name
		if st.why[i] == "" && lost[name] && !shown[name] {
			out = append(out, DemotedScope{Name: name, Hits: count[name]})
		}
	}
	return out
}

// ExpandHome expands a leading ~/ in p.
func ExpandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}
