package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/render"
	"github.com/zbmowrey/strata/engine/internal/search"
)

func init() { register(newSearchCmd) }

type searchFlags struct {
	kinds, types, tags, notTags, metas       []string
	domain, topic, status, trust, side       string
	runtime, updated, created, verified, pth string
	project, stale, scope                    string
	also, scopeNames, modules                []string
	limit                                    int
	explain, private, archived               bool
}

func newSearchCmd(a *app) *cobra.Command {
	var f searchFlags
	cmd := &cobra.Command{
		Use:   "search <query…>",
		Short: "Ranked one-line results across knowledge, scripts, playbooks and projects",
		Long: `Search the instance. Query syntax: whitespace = AND, OR between terms, "phrases",
-term excludes, term* prefix. Inline filters: kind: type: tag: -tag: domain: topic: status:
trust:(>=x) side:(<=x) runtime: updated:/created:/verified:(>DATE, <DATE, A..B, >30d)
stale: path:(glob) project: meta.<key>:

--also runs another wording of the same question in the same call (repeatable, at most 4).
Every wording gets the flag filters and the first query's inline filters; the rankings
interleave round-robin, the first query first, without duplicates, cut to --limit. Keep the
question as written first and add rewrites in the words the notes probably use.

If search.module_limit is positive, local results are followed by up to that many
keyword hits per registered module, capped by --limit per store. --module local
keeps only local hits. Explicit --module selections override this behavior.

Search scopes ([[search.scopes]] in config): a hit that belongs to a scope ranks lower unless
the scope is active. A scope's terms in the query, working inside one of its repos, a topic:
or path: filter on it, or --scope <name> activate it; --scope all turns the demotion off.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runSearch(cmd.Context(), strings.Join(args, " "), f)
		},
	}
	fl := cmd.Flags()
	fl.StringSliceVar(&f.kinds, "kind", nil, "kind filter (repeatable = OR)")
	fl.StringSliceVar(&f.types, "type", nil, "shard type filter")
	fl.StringSliceVar(&f.tags, "tag", nil, "tag filter (repeatable = AND)")
	fl.StringSliceVar(&f.notTags, "not-tag", nil, "exclude tag")
	fl.StringSliceVar(&f.metas, "meta", nil, "frontmatter key=value filter")
	for name, p := range map[string]*string{
		"domain": &f.domain, "topic": &f.topic, "status": &f.status, "trust": &f.trust, "side": &f.side,
		"runtime": &f.runtime, "updated": &f.updated, "created": &f.created, "verified": &f.verified,
		"path": &f.pth, "project": &f.project, "stale": &f.stale,
	} {
		fl.StringVar(p, name, "", name+" filter (same syntax as the inline "+name+": filter)")
	}
	fl.StringVar(&f.scope, "scope", "local", "search scopes to activate, comma-separated: a search.scopes name, all (no scope demotion) or none; local (the default) activates no scope by name")
	fl.StringArrayVar(&f.also, "also", nil, "another wording of the same question, merged round-robin (repeatable, max 4)")
	fl.StringSliceVar(&f.modules, "module", nil, "search these modules instead ([[modules]] names; local = this repository, all = every module); results are listed per store")
	fl.IntVar(&f.limit, "limit", 0, "maximum results (default from config, max 200); a script that fits the query is one more")
	fl.BoolVar(&f.explain, "explain", false, "print the score breakdown per hit")
	fl.BoolVar(&f.private, "private", false, "include the private tier")
	fl.BoolVar(&f.archived, "archived", false, "include archived documents")
	return cmd
}

// flagFilters converts flags into inline-equivalent filters.
func (f searchFlags) filters() ([]search.Filter, error) {
	var out []search.Filter
	add := func(key string, vals ...string) {
		for _, v := range vals {
			if v != "" {
				out = append(out, search.Filter{Key: key, Value: v})
			}
		}
	}
	add("kind", f.kinds...)
	add("type", f.types...)
	add("tag", f.tags...)
	for _, t := range f.notTags {
		out = append(out, search.Filter{Key: "tag", Value: t, Neg: true})
	}
	for k, v := range map[string]string{
		"domain": f.domain, "topic": f.topic, "status": f.status, "trust": f.trust, "side": f.side, "runtime": f.runtime,
		"updated": f.updated, "created": f.created, "verified": f.verified, "path": f.pth, "project": f.project, "stale": f.stale,
	} {
		add(k, v)
	}
	for _, m := range f.metas {
		k, v, ok := strings.Cut(m, "=")
		if !ok || k == "" {
			return nil, fail.New(fail.Usage, "use --meta key=value", "bad --meta %q", m)
		}
		out = append(out, search.Filter{Key: "meta." + k, Value: v})
	}
	return out, nil
}

func (a *app) runSearch(ctx context.Context, raw string, f searchFlags) error {
	format, err := a.formatOr("line", "line", "table", fmtJSON, fmtJSONL, "md")
	if err != nil {
		return err
	}
	q, err := search.Parse(raw)
	if err != nil {
		return fail.Wrap(fail.Usage, "see `strata search --help` for query syntax", err)
	}
	extra, err := f.filters()
	if err != nil {
		return err
	}
	q.Filters = append(q.Filters, sortFilters(extra)...)
	if len(q.Groups) == 0 && len(q.Filters) == 0 {
		return fail.New(fail.Usage, "pass search terms or filters", "empty query")
	}
	if f.scopeNames, err = splitScope(f.scope); err != nil {
		return err
	}
	alsos, err := parseAlso(f.also, q.Filters)
	if err != nil {
		return err
	}
	res, inst, err := a.execSearch(ctx, raw, q, alsos, f)
	var partial *partialSearchError
	if err != nil && !errors.As(err, &partial) {
		return err
	}
	a.emitSearch(inst, raw, q, res)
	if writeErr := a.printSearch(res, format, f.explain, partial); writeErr != nil {
		return writeErr
	}
	if partial != nil && format == fmtJSON {
		return renderedError{err}
	}
	return err
}

// splitScope returns the search scopes --scope names. local, the default,
// names none; the removed fleet search is a usage error.
func splitScope(v string) ([]string, error) {
	var names []string
	for _, s := range strings.Split(v, ",") {
		switch s = strings.TrimSpace(s); s {
		case "", "local":
		case config.RemovedScope:
			return nil, fail.New(fail.Usage, config.UseModules, "--scope %s was removed", s)
		default:
			names = append(names, s)
		}
	}
	return names, nil
}

// checkScopeNames rejects a --scope name the instance does not configure.
func checkScopeNames(names []string, cfg config.Search) error {
	known := make([]string, 0, 2+len(cfg.Scopes))
	known = append(known, search.ScopeAll, search.ScopeNone)
	for _, sc := range cfg.Scopes {
		known = append(known, sc.Name)
	}
	for _, n := range names {
		if !slices.Contains(known, n) {
			return fail.New(fail.Usage, "use --scope local or a search scope: "+strings.Join(known, ", "), "unknown scope %q", n)
		}
	}
	return nil
}

func sortFilters(fs []search.Filter) []search.Filter {
	// Map iteration above is unordered; sort for deterministic behavior.
	for i := 1; i < len(fs); i++ {
		for j := i; j > 0 && fs[j].Key < fs[j-1].Key; j-- {
			fs[j], fs[j-1] = fs[j-1], fs[j]
		}
	}
	return fs
}

// wording is one --also query: its raw text and parsed form.
type wording struct {
	raw string
	q   search.Query
}

// parseAlso parses the --also wordings; each inherits the main query's filters.
func parseAlso(raws []string, filters []search.Filter) ([]wording, error) {
	if len(raws) > search.MaxAlso {
		return nil, fail.New(fail.Usage, fmt.Sprintf("pass at most %d --also wordings", search.MaxAlso), "%d --also wordings", len(raws))
	}
	out := make([]wording, 0, len(raws))
	for _, raw := range raws {
		q, err := search.Parse(raw)
		if err != nil {
			return nil, fail.Wrap(fail.Usage, "see `strata search --help` for query syntax", err)
		}
		if len(q.Groups) == 0 {
			return nil, fail.New(fail.Usage, "give each --also search terms", "empty --also %q", raw)
		}
		q.Filters = append(q.Filters, filters...)
		out = append(out, wording{raw: raw, q: q})
	}
	return out, nil
}

func (a *app) execSearch(ctx context.Context, raw string, q search.Query, alsos []wording, f searchFlags) (*search.Result, *config.Instance, error) {
	inst, err := a.instance()
	if err != nil {
		return nil, nil, err
	}
	if err := checkScopeNames(f.scopeNames, inst.Config.Search); err != nil {
		return nil, nil, err
	}
	a.warnIgnored(inst)
	// The process's working directory is the caller's: a search run from
	// inside a scope's repo (with --root) activates the scope. A scope term
	// in any wording activates the scope for all of them.
	act := search.Activate{Names: f.scopeNames, Also: make([]search.Query, 0, len(alsos))}
	act.CWD, _ = os.Getwd()
	for _, w := range alsos {
		act.Also = append(act.Also, w.q)
	}
	if len(alsos) > 0 {
		act.Also = append(act.Also, q)
	}
	reqs := make([]search.Request, 0, 1+len(alsos))
	for _, w := range append([]wording{{raw: raw, q: q}}, alsos...) {
		reqs = append(reqs, search.Request{
			Activate: act,
			Query:    w.q, Raw: w.raw, Limit: f.limit, Explain: f.explain,
			Scope: search.Scope{Today: a.now(), Private: f.private, Archived: f.archived},
		})
	}
	if len(f.modules) > 0 {
		res, err := a.searchModules(ctx, inst, reqs, f.modules)
		return res, inst, err
	}
	run, done, err := a.searchRunner(ctx, inst)
	if err != nil {
		return nil, nil, err
	}
	defer done()
	limit := f.limit
	if limit <= 0 {
		limit = inst.Config.Search.DefaultLimit
	}
	res, err := runAll(run, reqs, limit)
	if err == nil && inst.Config.Search.ModuleLimit > 0 {
		a.appendModules(ctx, inst, reqs, res, min(limit, inst.Config.Search.ModuleLimit))
	}
	return res, inst, err
}

// warnIgnored names each [search] setting this build does not have: without it
// the listing is not the one the config asks for. --verbose has said it already.
func (a *app) warnIgnored(inst *config.Instance) {
	for _, w := range inst.Warnings {
		if !a.g.verbose && strings.HasPrefix(w, config.UnknownKey+"search.") {
			a.warnf("%s; this build ignores it", w)
		}
	}
}

// runAll runs every wording and interleaves their rankings (one wording: its
// own result).
func runAll(run func(search.Request) (*search.Result, error), reqs []search.Request, limit int) (*search.Result, error) {
	results := make([]*search.Result, 0, len(reqs))
	queries := make([]string, 0, len(reqs))
	for _, req := range reqs {
		res, err := run(req)
		if err != nil {
			return nil, err
		}
		results = append(results, res)
		queries = append(queries, req.Raw)
	}
	if len(results) == 1 {
		return results[0], nil
	}
	return search.Interleave(results, queries, limit), nil
}

// searchRunner opens the index once and returns a function that runs one
// request against it (full scan when the index is unavailable, else the
// shipped pipeline), plus its cleanup. Every path searches
// with the instance's synonyms.
func (a *app) searchRunner(ctx context.Context, inst *config.Instance) (func(search.Request) (*search.Result, error), func(), error) {
	_, ix, err := a.openIndex(ctx)
	if err != nil {
		// A lock is retryable, and an index of another schema version must
		// stop the search: a full scan ranks differently, and a caller that
		// passed --no-refresh is measuring the index.
		if fail.CodeOf(err) == fail.Locked || errors.Is(err, index.ErrSchemaMismatch) {
			return nil, nil, err
		}
		a.warnf("index unavailable (%v); falling back to a full scan without BM25 statistics", err)
		return a.withSynonyms(inst, func(req search.Request) (*search.Result, error) { return search.Fallback(ctx, inst, req) }, func() {})
	}
	closeIx := func() { _ = ix.Close() }
	p, err := a.openPipeline(ctx, ix, denseInline)
	if err != nil {
		closeIx()
		return nil, nil, err
	}
	return func(req search.Request) (*search.Result, error) {
		var res *search.Result
		healed, err := ix.Healed(ctx, func() (e error) { res, e = p.Search(ctx, req); return e })
		if healed {
			a.warnf("index was corrupt; rebuilt it from the markdown")
		}
		return res, err
	}, func() { p.Close(); closeIx() }, nil
}

// withSynonyms wraps a runner outside the pipeline (the full scan) so its
// requests carry the instance's synonyms.
func (a *app) withSynonyms(inst *config.Instance, run func(search.Request) (*search.Result, error), done func()) (func(search.Request) (*search.Result, error), func(), error) {
	syn, err := search.LoadSynonyms(inst.Path(inst.Config.Search.Synonyms))
	if err != nil {
		return nil, nil, fmt.Errorf("synonyms: %w", err)
	}
	return func(req search.Request) (*search.Result, error) {
		req.Synonyms = syn
		return run(req)
	}, done, nil
}

func (a *app) printSearch(res *search.Result, format string, explain bool, partial *partialSearchError) error {
	switch format {
	case fmtJSON:
		var detail map[string]any
		if partial != nil {
			detail = errorDetail(partial)
			detail["modules"] = partial.modules
		}
		return render.JSON(a.io.Out, struct {
			*search.Result
			V     int            `json:"v"`
			Error map[string]any `json:"error,omitempty"`
		}{res, 1, detail})
	case fmtJSONL:
		return render.JSONL(a.io.Out, res.Hits)
	case "md":
		return a.searchMD(res)
	default:
		return a.searchLines(res, format == "table", explain)
	}
}

// kindLabel is the second column: shard/gotcha, script/ro, playbook…
func kindLabel(h search.Hit) string {
	switch h.Kind {
	case "shard", "inbox":
		if h.Type != "" {
			return h.Kind + "/" + h.Type
		}
	case "script":
		abbr := map[string]string{"read-only": "ro", "writes-local": "wl", "network": "net", "destructive": "DESTR"}[h.SideEffect]
		if abbr != "" {
			return "script/" + abbr
		}
	}
	return h.Kind
}

// departedListed is how many departing shard ids the continuation line names.
const departedListed = 2

// departedLine is the continuation line under a hit that other shards break
// on purpose (departs_from); it is never truncated. "" for other hits.
func departedLine(h search.Hit) string {
	if len(h.Departures) == 0 {
		return ""
	}
	return "  ↳ departed by: " + search.ListIDs(h.Departures, departedListed) + "\n"
}

// hitText is the descriptive column: state markers, then title and summary.
func hitText(h search.Hit) string {
	text := h.Title
	if h.Summary != "" && h.Title != h.Summary {
		if h.Title == "" || h.Title == h.ID {
			text = h.Summary
		} else {
			text = h.Title + " — " + h.Summary
		}
	}
	if h.Proposed {
		text = "[proposed] " + text
	}
	if h.Stale {
		text = "⚠ " + text
	}
	if h.Drifted {
		text = "(drifted) " + text
	}
	if h.Status == "superseded" || h.Status == "deprecated" || h.Status == "archived" {
		text = "(" + h.Status + ") " + text
	}
	if h.Expired {
		text = "(expired " + h.Expires + ") " + text
	}
	return render.OneLine(text)
}

func (a *app) printHitExplain(e *search.Explain, dense bool) error {
	if err := a.printf("    bm25=%.4f norm=%.4f syn=%.2f fuzzy=%.2f × status %.2f × trust %.2f × stale %.2f × kind %.2f exact=%v\n",
		e.BM25, e.Norm, e.Synonym, e.Fuzzy, e.Status, e.Trust, e.Stale, e.KindMult, e.Exact); err != nil {
		return err
	}
	if !dense {
		return nil
	}
	named := ""
	if e.ProjectRank > 0 {
		named = fmt.Sprintf(" · named project rank %d", e.ProjectRank)
	}
	return a.printf("    lexical rank %s · dense rank %s cosine=%.4f%s · fused=%.4f\n", rankText(e.LexRank), rankText(e.DenseRank), e.Cosine, named, e.Fused)
}

// printHitDetail is --explain's per-hit block: the score breakdown and, with
// --also, the wording that found the hit.
func (a *app) printHitDetail(h search.Hit, res *search.Result) error {
	if h.Explain != nil {
		if err := a.printHitExplain(h.Explain, res.Dense != nil); err != nil {
			return err
		}
	}
	if e := h.Explain; e != nil && e.Scope > 0 {
		if err := a.printf("    scope × %.2f (%s)\n", e.Scope, e.ScopeWhy); err != nil {
			return err
		}
	}
	if len(res.Also) == 0 {
		return nil
	}
	return a.printf("    via %q\n", h.Via)
}

func rankText(r int) string {
	if r == 0 {
		return "—"
	}
	return strconv.Itoa(r)
}

// denseExplain describes how the lexical list matched and the fusion weights.
func denseExplain(d *search.Dense) string {
	why := "a lexical hit matched every query term"
	if d.Gate == search.GateRelaxed {
		why = "no lexical hit matched every query term"
	}
	return fmt.Sprintf("dense: gate=%s (%s) → RRF k=%d, lexical %g : dense %g · %d lexical + %d dense candidates · %s query %.1f ms",
		d.Gate, why, d.K, d.LexWeight, d.DenseWeight, d.Lexical, d.Candidates, d.Model, d.EmbedMS)
}

// explainHeader is --explain's preamble: how the lexical list matched and the
// active search scopes.
func (a *app) explainHeader(res *search.Result) error {
	if res.Dense != nil {
		if err := a.printf("%s\n", denseExplain(res.Dense)); err != nil {
			return err
		}
	}
	if len(res.ActiveScopes) == 0 {
		return nil
	}
	return a.printf("scopes active: %s\n", strings.Join(res.ActiveScopes, ", "))
}

func (a *app) searchLines(res *search.Result, table, explain bool) error {
	width := a.width()
	if explain {
		if err := a.explainHeader(res); err != nil {
			return err
		}
	}
	idW, kindW := 8, 8
	for _, h := range res.Hits {
		idW, kindW = max(idW, render.Runes(h.ID)), max(kindW, render.Runes(kindLabel(h)))
	}
	idW = min(idW, 40)
	if table && len(res.Hits) > 0 {
		if err := a.printf("%s  %s  %s  %s\n", render.Pad("ID", idW), render.Pad("KIND", kindW), "SCORE", "TITLE"); err != nil {
			return err
		}
	}
	heads := groupHeads(res)
	for i, h := range res.Hits {
		if err := a.printf("%s", heads[i]); err != nil {
			return err
		}
		prefix := fmt.Sprintf("%s  %s  %4.2f  ", render.PadKeep(h.ID, idW), render.Pad(kindLabel(h), kindW), h.Score)
		line := prefix + render.Truncate(hitText(h), width-render.Runes(prefix))
		if err := a.printf("%s\n%s", strings.TrimRight(line, " "), departedLine(h)); err != nil {
			return err
		}
		if explain {
			if err := a.printHitDetail(h, res); err != nil {
				return err
			}
		}
	}
	if err := a.printf("%s", heads[len(res.Hits)]); err != nil {
		return err
	}
	return a.searchFooter(res)
}

// groupHeads maps the index of each store's first hit to its header line
// (listings of several stores; empty otherwise). A store without hits shares the index
// of the next store's first hit, or of the end of the listing.
func groupHeads(res *search.Result) map[int]string {
	heads := map[int]string{}
	at := 0
	for _, g := range res.Groups {
		heads[at] += fmt.Sprintf("── %s · %d of %d\n", g.Label, g.Hits, g.Total)
		at += g.Hits
	}
	return heads
}

func (a *app) searchFooter(res *search.Result) error {
	var parts []string
	if res.Stale > 0 {
		parts = append(parts, fmt.Sprintf("⚠ %d stale", res.Stale))
	}
	if n := driftedHits(res.Hits); n > 0 {
		parts = append(parts, fmt.Sprintf("%d drifted (a cited file changed; `strata show` names it)", n))
	}
	if more := res.Total - len(res.Hits); more > 0 && len(res.Hits) > 0 {
		parts = append(parts, fmt.Sprintf("%d more results (use --limit)", more))
	}
	if len(res.Hits) == 0 {
		parts = append(parts, "no results")
	}
	if res.QID != "" {
		// The query id, last on the footer: a few tokens that let a later
		// show (and anyone reading the telemetry) name this search.
		parts = append(parts, "q:"+res.QID)
	}
	if len(parts) > 0 {
		if err := a.printf("%s\n", strings.Join(parts, " · ")); err != nil {
			return err
		}
	}
	for _, s := range res.Suggestions {
		if err := a.printf("  %s\n", s); err != nil {
			return err
		}
	}
	for _, d := range res.DemotedScopes {
		if err := a.printf("scope %s demoted %d hits: add --scope %s or name it in the query\n", d.Name, d.Hits, d.Name); err != nil {
			return err
		}
	}
	return nil
}

func driftedHits(hits []search.Hit) int {
	n := 0
	for _, h := range hits {
		if h.Drifted {
			n++
		}
	}
	return n
}

func (a *app) searchMD(res *search.Result) error {
	heads := groupHeads(res)
	for i, h := range res.Hits {
		if err := a.printf("%s- **%s** (%s, %.2f) — %s\n%s", heads[i], h.ID, kindLabel(h), h.Score, hitText(h), departedLine(h)); err != nil {
			return err
		}
	}
	if err := a.printf("%s", heads[len(res.Hits)]); err != nil {
		return err
	}
	return a.searchFooter(res)
}
