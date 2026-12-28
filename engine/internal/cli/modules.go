package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/modules"
	"github.com/zbmowrey/strata/engine/internal/render"
	"github.com/zbmowrey/strata/engine/internal/search"
)

func init() { register(newModulesCmd) }

func newModulesCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "modules",
		Short: "List registered modules or manage live and pinned notes from other repositories",
		Args:  cobra.NoArgs,
		RunE:  a.listModules,
		Long: `A module is another repository's exported notes, copied at a pinned commit.
Declare it here ([[modules]] name and path in .strata/config.toml); the other repository
must allow it ([export] paths in its own committed configuration). Then:

  strata modules list                        list names and descriptions (also: strata modules)
  strata modules register tube ../tube --description "Video archive troubleshooting"
  strata modules sync                        copy the pinned notes (pins a new module)
  strata search --module <name> '<terms>'    search that module only
  strata search --module local,<name> '…'    this repository and the module, listed apart
  strata show <name>:<id>                    read one of its notes`,
	}
	cmd.AddCommand(&cobra.Command{Use: "list", Short: "List registered modules and descriptions without contacting providers", Args: cobra.NoArgs, RunE: a.listModules}, newModulesRegisterCmd(a), newModulesSyncCmd(a), newModulesStatusCmd(a), newModulesExportsCmd(a))
	return cmd
}

func newModulesSyncCmd(a *app) *cobra.Command {
	var update bool
	cmd := &cobra.Command{
		Use:   "sync [<name>…]",
		Short: "Copy each module's exported notes at its pinned commit",
		RunE: func(cmd *cobra.Command, args []string) error {
			inst, err := a.instance()
			if err != nil {
				return err
			}
			gone, err := a.tidyModules(inst)
			if err != nil {
				return err
			}
			if len(args) == 0 && gone && len(inst.Config.Modules) == 0 {
				return nil // the last module was removed
			}
			if len(args) == 0 {
				args = []string{modules.All}
			}
			names, err := modules.Select(inst, args)
			if err != nil {
				return err
			}
			var failed error // one module's refusal does not stop the others
			for _, name := range names {
				failed = joinStores(failed, a.syncModule(cmd.Context(), inst, name, update))
			}
			if failed != nil {
				return fmt.Errorf("sync: %w", failed)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&update, "update", false, "move the pin to the tip of the provider's main branch first")
	return cmd
}

// tidyModules removes what is left of modules that are no longer declared and
// reports whether there was any.
func (a *app) tidyModules(inst *config.Instance) (bool, error) {
	gone, err := modules.Tidy(inst)
	if err != nil {
		return false, fmt.Errorf("sync: %w", err)
	}
	if len(gone) == 0 {
		return false, nil
	}
	return true, a.printf("removed, no longer declared: %s\n", strings.Join(gone, ", "))
}

func (a *app) syncModule(ctx context.Context, inst *config.Instance, name string, update bool) error {
	m, ok := modules.Find(inst, name)
	if !ok {
		return fail.New(fail.Usage, "name a declared module", "%q is not a module", name)
	}
	if m.Live {
		return a.printf("%s is live. No sync needed.\n", name)
	}
	res, err := modules.Sync(ctx, inst, m, update)
	if err != nil {
		return err
	}
	state := "pinned"
	if res.Moved {
		state = "pin moved: commit .strata/" + modules.LockFile
	}
	return a.printf("%s @ %s (%s) · %s · %d changed · %s\n", name, modules.Short(res.Pin.Commit), res.Pin.Date, render.Plural(res.Files, "note"), res.Changed, state)
}

func newModulesStatusCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   cmdStatus,
		Short: "Show live providers, snapshot pins and availability",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			format, err := a.formatOr("line", "line", fmtJSON)
			if err != nil {
				return err
			}
			inst, err := a.instance()
			if err != nil {
				return err
			}
			states, err := modules.Status(cmd.Context(), inst)
			if err != nil {
				return fmt.Errorf("module status: %w", err)
			}
			if format == fmtJSON {
				return render.JSON(a.io.Out, map[string]any{"v": 1, "modules": states})
			}
			for _, s := range states {
				line := fmt.Sprintf("%s  %s  %s behind", s.Name, s.Path, render.Plural(s.Behind, "commit"))
				switch {
				case s.Direct:
					line = fmt.Sprintf("%s  %s  live (direct)", s.Name, s.Path)
				case s.Live:
					line = fmt.Sprintf("%s  %s  live", s.Name, s.Path)
				case s.Pin.Commit != "":
					line += fmt.Sprintf(" · pinned %s (%s) · %s", modules.Short(s.Pin.Commit), s.Pin.Date, render.Plural(s.Files, "note"))
				}
				if s.Problem != "" {
					line += " · " + s.Problem
				}
				if err := a.printf("%s\n", line); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func newModulesExportsCmd(a *app) *cobra.Command {
	var ref string
	cmd := &cobra.Command{
		Use:   "exports",
		Short: "List the files this repository would hand to others",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			inst, err := a.instance()
			if err != nil {
				return err
			}
			files, err := modules.Exports(cmd.Context(), inst, ref)
			if err != nil {
				return fmt.Errorf("exports: %w", err)
			}
			return a.printf("%s\n", strings.Join(files, "\n"))
		},
	}
	cmd.Flags().StringVar(&ref, "ref", "refs/heads/main", "commit or branch to read (others get what main exports)")
	return cmd
}

// joinStores preserves each store's remedy alongside the joined errors.
// HintOf alone would only follow the first matching error.
func joinStores(errs ...error) error {
	var hints []string
	for _, err := range errs {
		if hint := fail.HintOf(err); hint != "" {
			hints = append(hints, hint)
		}
	}
	joined := errors.Join(errs...)
	return fail.Wrap(fail.CodeOf(joined), strings.Join(hints, "; "), joined)
}

type partialSearchError struct {
	error
	modules []string
}

func (e *partialSearchError) Unwrap() error { return e.error }

// searchModules runs reqs in each selected store (modules.Local is this
// instance) and lists the stores one after the other. Scores of different
// stores are not comparable, so nothing is merged; the listing budget is
// split between the stores, the first one getting the remainder.
func (a *app) searchModules(ctx context.Context, inst *config.Instance, reqs []search.Request, names []string) (*search.Result, error) {
	names, err := modules.Select(inst, names)
	if err != nil {
		return nil, err
	}
	limit := reqs[0].Limit
	if limit <= 0 {
		limit = inst.Config.Search.DefaultLimit
	}
	out := &search.Result{Query: reqs[0].Raw}
	var failed []string
	var problems []error
	for i, name := range names {
		share := limit / len(names)
		if i < limit%len(names) {
			share++
		}
		label, res, err := a.searchStore(ctx, inst, name, reqs, max(share, 1), false)
		if err != nil {
			if len(names) == 1 {
				return nil, err
			}
			failed = append(failed, name)
			problems = append(problems, err)
			continue
		}
		appendStore(out, res, name, label)
		out.Total += res.Total
		if len(names) == 1 {
			out.Suggestions = res.Suggestions
		}
	}
	if len(failed) > 0 {
		problem := joinStores(problems...)
		if len(out.Groups) == 0 {
			return nil, problem
		}
		return out, &partialSearchError{fail.Wrap(fail.Partial, fail.HintOf(problem), problem), failed}
	}
	return out, nil
}

// appendModules preserves the complete local ranking. An offline or unsynced
// provider must never make the local knowledge base unavailable. This instance
// is listed first even without a hit, so the search counts as one of its own
// notes too. The total takes only the module hits listed: --limit brings no more.
func (a *app) appendModules(ctx context.Context, inst *config.Instance, reqs []search.Request, out *search.Result, limit int) {
	for _, decl := range inst.Config.Modules {
		label, res, err := a.searchStore(ctx, inst, decl.Name, reqs, limit, true)
		if err != nil {
			reason := "unavailable"
			if errors.Is(err, modules.ErrNotSynced) {
				reason = "not_synced"
			}
			out.Skipped = append(out.Skipped, search.SkippedModule{Module: decl.Name, Reason: reason})
			remedy := ""
			if hint := fail.HintOf(err); hint != "" {
				remedy = " (" + hint + ")"
			}
			a.warnf("skipping module %s: %v%s", decl.Name, err, remedy)
			continue
		}
		if len(res.Hits) == 0 {
			continue
		}
		if len(out.Groups) == 0 {
			out.Groups = append(out.Groups, search.StoreGroup{Name: modules.Local, Label: "this repository", Hits: len(out.Hits), Total: out.Total})
		}
		appendStore(out, res, decl.Name, label)
		out.Total += len(res.Hits)
	}
}

// appendStore lists res under its own header; the caller counts its total.
func appendStore(out, res *search.Result, name, label string) {
	for j := range res.Hits {
		if name != modules.Local {
			res.Hits[j].Module = name
			res.Hits[j].ID = name + ":" + res.Hits[j].ID
		}
	}
	out.Groups = append(out.Groups, search.StoreGroup{Name: name, Label: label, Hits: len(res.Hits), Total: res.Total})
	out.Hits = append(out.Hits, res.Hits...)
	out.Stale += res.Stale
	out.MS += res.MS
}

// searchStore runs reqs in one store with its own index and full pipeline.
func (a *app) searchStore(ctx context.Context, inst *config.Instance, name string, reqs []search.Request, limit int, lexical bool) (label string, res *search.Result, err error) {
	reqs = slices.Clone(reqs)
	for i := range reqs {
		reqs[i].Limit = limit
	}
	if name == modules.Local {
		run, done, err := a.searchRunner(ctx, inst)
		if err != nil {
			return "", nil, err
		}
		defer done()
		res, err = runAll(run, reqs, limit)
		return "this repository", res, err
	}
	m, err := modules.Open(inst, name)
	if err != nil {
		return "", nil, fmt.Errorf("search: %w", err)
	}
	if lexical {
		m.Inst.Config.Search.Dense = config.DenseOff
	}
	for i := range reqs {
		reqs[i].ModulePreview = lexical
		reqs[i].SuggestionPrefix = name + ":"
		reqs[i].Scope.Private = false
		reqs[i].Activate = search.Activate{} // search scopes are this instance's
	}
	ix, stats, err := m.OpenIndex(ctx, index.Options{NoRefresh: a.g.noRefresh, StrictFresh: a.g.strictFresh})
	if err != nil {
		return "", nil, fmt.Errorf("module %s: %w", name, err)
	}
	a.warnSkippedRefresh(stats, "module "+name+": ")
	defer func() { _ = ix.Close() }()
	if m.Live && !m.Direct {
		s := search.New(ix)
		res, err = runAll(func(r search.Request) (*search.Result, error) { return s.Search(ctx, r) }, reqs, limit)
		return m.Label(), res, err
	}
	p, err := a.openPipeline(ctx, ix, denseInline)
	if err != nil {
		return "", nil, fmt.Errorf("module %s: %w", name, err)
	}
	defer p.Close()
	res, err = runAll(func(r search.Request) (*search.Result, error) { return p.Search(ctx, r) }, reqs, limit)
	return m.Label(), res, err
}

// showModules resolves the ids this instance lacks and a declared module
// prefixes ("<module>:<id>") in that module's copy. An id of this instance
// always wins. The documents are marked with their module. A module that cannot be opened costs
// only its own ids: the error comes back after the rest is resolved.
func (a *app) showModules(ctx context.Context, inst *config.Instance, req search.ShowRequest, res *search.ShowResult) (failed error) {
	missing, given := res.Missing, req.IDs
	res.Missing = nil
	var names []string // in the order asked
	asked := map[string][]string{}
	for _, miss := range missing {
		decl, id, ok := modules.SplitID(inst, miss.ID)
		if !ok {
			res.Missing = append(res.Missing, miss)
			continue
		}
		if asked[decl.Name] == nil {
			names = append(names, decl.Name)
		}
		asked[decl.Name] = append(asked[decl.Name], id)
	}
	for _, name := range names {
		req.IDs = asked[name]
		got, label, err := a.showInModule(ctx, inst, name, req)
		if err != nil {
			for _, id := range req.IDs {
				res.Missing = append(res.Missing, search.Missing{ID: name + ":" + id})
			}
			failed = joinStores(failed, err)
			continue
		}
		addModuleDocs(res, got, name, label)
	}
	if len(names) > 0 {
		orderAsGiven(res.Docs, given)
	}
	return failed
}

// orderAsGiven puts the requested documents in the order of ids, whichever store
// they came from, and the linked ones after them.
func orderAsGiven(docs []search.ShownDoc, ids []string) {
	at := make(map[string]int, len(ids))
	for i, id := range slices.Backward(ids) { // the first of a repeated id counts
		at[strings.TrimSpace(id)] = i
	}
	rank := func(d search.ShownDoc) int {
		if d.Linked {
			return len(ids)
		}
		return at[d.Requested]
	}
	slices.SortStableFunc(docs, func(a, b search.ShownDoc) int { return rank(a) - rank(b) })
}

// addModuleDocs appends what a module's copy answered, its ids prefixed.
func addModuleDocs(res, got *search.ShowResult, name, label string) {
	for _, d := range got.Docs {
		d.ID, d.Module = name+":"+d.ID, label
		if d.Requested != "" { // empty on a linked document
			d.Requested = name + ":" + d.Requested
		}
		res.Docs = append(res.Docs, d)
	}
	for _, m := range got.Missing {
		m.ID = name + ":" + m.ID
		for i, s := range m.Suggestions {
			m.Suggestions[i] = name + ":" + s
		}
		res.Missing = append(res.Missing, m)
	}
}

func (a *app) showInModule(ctx context.Context, inst *config.Instance, name string, req search.ShowRequest) (*search.ShowResult, string, error) {
	m, err := modules.Open(inst, name)
	if err != nil {
		return nil, "", fmt.Errorf("show: %w", err)
	}
	ix, stats, err := m.OpenIndex(ctx, index.Options{NoRefresh: a.g.noRefresh, StrictFresh: a.g.strictFresh})
	if err != nil {
		return nil, "", fmt.Errorf("module %s: %w", name, err)
	}
	a.warnSkippedRefresh(stats, "module "+name+": ")
	defer func() { _ = ix.Close() }()
	got, err := search.New(ix).Show(ctx, m.Inst.Root, req)
	if err != nil {
		return nil, "", fmt.Errorf("module %s: %w", name, err)
	}
	return got, m.Label(), nil
}

// refuseModuleRun stops `strata run <module>:<id>`: a module is notes at a
// pin, and a script needs its own repository's files, tools and policy.
func refuseModuleRun(inst *config.Instance, id string) error {
	m, script, ok := modules.SplitID(inst, id)
	if !ok {
		return nil
	}
	return fail.New(fail.Usage, "run it in its own repository: `strata --root "+m.Path+" run "+script+" -- …` (check its side effects first)", "modules do not run scripts")
}

type moduleEntry struct {
	Direct      bool   `json:"direct,omitempty"`
	Live        bool   `json:"live,omitempty"`
	Path        string `json:"path"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (a *app) listModules(_ *cobra.Command, _ []string) error {
	format, err := a.formatOr("line", "line", fmtJSON)
	if err != nil {
		return err
	}
	inst, err := a.instance()
	if err != nil {
		return err
	}
	entries := make([]moduleEntry, 0, len(inst.Config.Modules))
	width := 0
	for _, m := range inst.Config.Modules {
		entries = append(entries, moduleEntry{m.Direct, m.Live, m.Path, m.Name, render.OneLine(m.Description)})
		width = max(width, len(m.Name))
	}
	if format == fmtJSON {
		return render.JSON(a.io.Out, map[string]any{"v": 1, "modules": entries})
	}
	if len(entries) == 0 {
		return a.printf("No registered modules. Use strata modules register <name> <path>.\n")
	}
	for _, e := range entries {
		line := e.Name
		if e.Description != "" {
			line = fmt.Sprintf("%-*s  %s", width, e.Name, e.Description)
		}
		if e.Direct {
			line += " (live, direct)"
		} else if e.Live {
			line += " (live)"
		}
		if err := a.printf("%s\n", line); err != nil {
			return err
		}
	}
	return nil
}

func newModulesRegisterCmd(a *app) *cobra.Command {
	var m config.Module
	cmd := &cobra.Command{
		Use:     "register <name> <path>",
		Short:   "Declare a local provider without syncing its notes",
		Example: `  strata modules register tube ../tube --description "Video archive troubleshooting" --include 'knowledge/app/tube/*.md'`,
		Args:    cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			format, err := a.formatOr("line", "line", fmtJSON)
			if err != nil {
				return err
			}
			inst, err := a.instance()
			if err != nil {
				return err
			}
			m.Name, m.Path = args[0], args[1]
			m.Live = m.Live || m.Direct
			m.Description = render.OneLine(m.Description)
			if err := modules.Register(inst, m); err != nil {
				return fmt.Errorf("register: %w", err)
			}
			if format == fmtJSON {
				return render.JSON(a.io.Out, map[string]any{"v": 1, "module": moduleEntry{m.Direct, m.Live, m.Path, m.Name, m.Description}})
			}
			if m.Live {
				return a.printf("Registered %s (live).\n", m.Name)
			}
			return a.printf("Registered %s. Run strata modules sync %s to copy its notes.\n", m.Name, m.Name)
		},
	}
	cmd.Flags().BoolVar(&m.Direct, "direct", false, "use a trusted checkout’s local index including unexported records (implies --live)")
	cmd.Flags().BoolVar(&m.Live, "live", false, "search the current local exports without a commit or sync")
	cmd.Flags().StringVar(&m.Description, "description", "", "short description for the module list")
	cmd.Flags().StringArrayVar(&m.Paths, "include", nil, "keep exported files matching this glob (repeatable, default all)")
	return cmd
}

// moduleTarget resolves a single direct store before the normal command runs.
// Only explicitly supported knowledge commands can select a writing destination.
func (a *app) moduleTarget(cmd *cobra.Command) {
	cmd.Flags().StringVar(&a.g.targetModule, "module", "", "operate in one registered direct module")
	cmd.PreRunE = func(c *cobra.Command, _ []string) error {
		if !c.Flags().Changed("module") {
			return nil
		}
		home, err := a.instance()
		if err != nil {
			return err
		}
		name := a.g.targetModule
		decl, ok := modules.Find(home, name)
		if !ok || !decl.Direct {
			return fail.New(fail.Usage, "choose one direct module from strata modules list or omit --module to work locally", "%q is not a direct module", name)
		}
		m, err := modules.Open(home, name)
		if err != nil {
			return fmt.Errorf("resolve destination: %w", err)
		}
		a.g.root = m.Inst.Root
		return nil
	}
}
