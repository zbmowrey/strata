// Package config loads, defaults and validates `.strata/config.toml`
// (docs/spec/09-cli.md §6). Every key is optional; defaults are compiled in.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/pelletier/go-toml/v2"

	"github.com/zbmowrey/strata/engine/internal/fail"
)

// Dir is the instance metadata directory; File is the config file inside it.
const (
	Dir  = ".strata"
	File = "config.toml"
)

// Config is the instance configuration.
type Config struct {
	Modules   []Module  `toml:"modules"`
	Export    Export    `toml:"export"`
	Engine    Engine    `toml:"engine"`
	Hooks     Hooks     `toml:"hooks"`
	Garden    Garden    `toml:"garden"`
	Telemetry Telemetry `toml:"telemetry"`
	Search    Search    `toml:"search"`
	Paths     Paths     `toml:"paths"`
	Projects  Projects  `toml:"projects"`
	Gates     Gates     `toml:"gates"`
	Scripts   Scripts   `toml:"scripts"`
	Knowledge Knowledge `toml:"knowledge"`
	Dupes     Dupes     `toml:"dupes"`
}

// Dupes configures duplicate detection beyond the fixed lexical rules
// (docs/spec/07-gardener.md §2).
type Dupes struct {
	// DenseThreshold is the embedding cosine at or above which two shards
	// are duplicate candidates (stored vectors, docs/embeddings.md). 0 turns
	// the dense signal off; the lexical rules always apply.
	DenseThreshold float64 `toml:"dense_threshold"`
	// DenseAdvisory is the embedding cosine at or above which `strata new
	// shard` and `strata file --new` list a stored shard as related: the
	// nearest few are printed for the writer to check and never block the
	// create (know R-53). 0 turns the list off.
	DenseAdvisory float64 `toml:"dense_advisory"`
	// MaxDenseTasks caps the dense-only merge-duplicates tasks in one garden
	// plan (highest cosine first).
	MaxDenseTasks int `toml:"max_dense_tasks"`
}

// Scriptify bounds the garden's scriptify tasks (docs/spec/07-gardener.md §2):
// a normalized bash command is a candidate only when it repeated MinRepeats
// times across MinSessions sessions on MinDays distinct days.
type Scriptify struct {
	// Skip lists program names (the event's first_token) that are never
	// candidates: navigation, inspection and tools that already run scripts.
	Skip        []string `toml:"skip"`
	MinRepeats  int      `toml:"min_repeats"`
	MinSessions int      `toml:"min_sessions"`
	MinDays     int      `toml:"min_days"`
	// MinLength skips commands whose typical length is below this many bytes.
	MinLength int `toml:"min_length"`
	// MaxTasks caps the tasks in one plan, ranked by sessions × repeats; 0
	// plans none.
	MaxTasks int `toml:"max_tasks"`
}

// DefaultScriptifySkip is the default `[garden.scriptify] skip` list.
func DefaultScriptifySkip() []string {
	return strings.Fields(`cd ls pwd cat head tail less wc tree du df stat file which command type echo printf true test [ [[
	grep rg find sed awk sort uniq cut tr jq xargs diff tee git gh mkdir rm cp mv touch chmod ln export set source env
	for while if sleep time timeout open strata go python python3 uv node npm npx pnpm yarn cargo make just sh bash zsh`)
}

// Engine pins the minimum engine version.
type Engine struct {
	MinVersion string `toml:"min_version"`
}

// Paths locates the instance's content directories (relative to the root).
type Paths struct {
	Knowledge string   `toml:"knowledge"`
	Scripts   string   `toml:"scripts"`
	Projects  string   `toml:"projects"`
	Skills    []string `toml:"skills"`
}

// Knowledge holds shard limits and lifecycle defaults.
type Knowledge struct {
	ReviewAfter   map[string]Duration `toml:"review_after"`
	ColdAfter     Duration            `toml:"cold_after"`
	ExtraRequired []string            `toml:"extra_required"`
	MaxBodyLines  int                 `toml:"max_body_lines"`
	MaxBodyBytes  int                 `toml:"max_body_bytes"`
	MaxSummary    int                 `toml:"max_summary"`
	MaxTitle      int                 `toml:"max_title"`
	MaxSections   int                 `toml:"max_sections"`
	MaxLinks      int                 `toml:"max_links"`
	// DepartureReasons is the vocabulary of a departs_from entry's reason
	// (docs/spec/02-knowledge.md §2.4); empty accepts any non-empty reason.
	DepartureReasons []string `toml:"departure_reasons"`
}

// Search holds ranking configuration.
type Search struct {
	ModuleLimit  int                `toml:"module_limit"` // Extra lexical results per registered store. Zero keeps searches local.
	Weights      map[string]float64 `toml:"weights"`
	KindBoost    map[string]float64 `toml:"kind_boost"`
	Synonyms     string             `toml:"synonyms"`
	DefaultLimit int                `toml:"default_limit"`
	// PhraseSynonyms matches multi-word synonym phrases (up to 4 consecutive
	// query tokens) against synonym groups, not single tokens only.
	PhraseSynonyms bool `toml:"phrase_synonyms"`
	// RelaxGateDF limits the any-term fallback to documents holding at least
	// one rare term (df ≤ this fraction of documents) while still scoring
	// every term. 0 = off. Cuts the fallback's cost on large corpora; it engages
	// only when the fraction gives a df limit of at least 50 documents.
	RelaxGateDF float64 `toml:"relax_gate_df"`
	// TagDrive plans searches with a small tag filter (≤ 100 documents) from
	// the tag index, probing FTS per tagged document instead of matching the
	// whole corpus. Results unchanged.
	TagDrive bool `toml:"tag_drive"`
	// SkipCounts avoids count queries whose answer is already known: the
	// relaxed fallback's total (never used) and any total the scored query
	// already enumerated (fewer rows than the candidate pool). Results unchanged.
	SkipCounts bool `toml:"skip_counts"`
	// FuzzyRanked, when a query word has no index hit, picks typo candidates
	// by trigram bm25 over the missing words instead of the first rows by
	// document id, which a common suffix fills at scale, and scores their
	// similarity on the missing words only. The typo stage then runs only
	// for a missing word.
	FuzzyRanked bool `toml:"fuzzy_ranked"`
	// Dense enables local dense (embedding) retrieval fused with the lexical
	// ranking (docs/embeddings.md): "auto" uses it when the model is
	// installed, "off" never does.
	Dense string `toml:"dense"`
	// ScopeDemote is the default multiplier for a hit that belongs to a
	// search scope no part of the request activated (docs/spec/03-search.md
	// §4a). It has no effect without Scopes.
	ScopeDemote float64 `toml:"scope_demote"`
	// Scopes declares the search scopes. None = no demotion.
	Scopes []SearchScope `toml:"scopes"`
	// DriftCheck marks listed and shown shards whose cited file no longer
	// matches a source's recorded `hash` (02 §2.1). One stat per cited file
	// of the hits returned; ranking is unchanged.
	DriftCheck bool `toml:"drift_check"`
}

// SearchScope is a set of documents about one subject (an app, a client)
// that rank lower unless the request is about that subject.
type SearchScope struct {
	Name string `toml:"name"`
	// Paths (globs on the root-relative path) and Topics select the members;
	// Exempt globs take documents back out (hubs, overviews).
	Paths  []string `toml:"paths"`
	Topics []string `toml:"topics"`
	Exempt []string `toml:"exempt"`
	// Terms are query words or phrases that activate the scope; Repos are
	// directories that activate it when the caller works inside one.
	Terms []string `toml:"terms"`
	Repos []string `toml:"repos"`
	// Demote overrides search.scope_demote for this scope (0 = unset).
	Demote float64 `toml:"demote"`
}

// ReservedScopeNames cannot name a search scope: `strata search --scope`
// gives them their own meaning.
var ReservedScopeNames = []string{"local", RemovedScope, "all", "none"}

// RemovedScope is the --scope value of the removed fleet search. It stays
// reserved, so the usage error that names modules is never ambiguous.
const RemovedScope = "fleet"

// UseModules says what replaced fleet search (docs/spec/15-modules.md).
const UseModules = "declare the other repository under [[modules]] and search it with --module <name>"

// FederationRemoved is the one warning for a config that still has
// [federation]: the setting is ignored, everything else works.
const FederationRemoved = "config.toml: [federation] was removed and is ignored; delete it, and to use another repository's notes " + UseModules

var scopeNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// validateScopes checks search.scope_demote and every [[search.scopes]] entry.
func (s *Search) validateScopes() []error {
	var errs []error
	if s.ScopeDemote <= 0 || s.ScopeDemote > 1 {
		errs = append(errs, fmt.Errorf("search.scope_demote must be > 0 and ≤ 1, got %g", s.ScopeDemote))
	}
	seen := map[string]bool{}
	for i, sc := range s.Scopes {
		at := fmt.Sprintf("search.scopes[%d]", i)
		switch {
		case !scopeNameRE.MatchString(sc.Name):
			errs = append(errs, fmt.Errorf("%s.name must match %s, got %q", at, scopeNameRE, sc.Name))
		case oneOf(sc.Name, ReservedScopeNames...):
			errs = append(errs, fmt.Errorf("%s.name %q is reserved", at, sc.Name))
		case seen[sc.Name]:
			errs = append(errs, fmt.Errorf("%s.name %q is declared twice", at, sc.Name))
		}
		seen[sc.Name] = true
		if len(sc.Paths)+len(sc.Topics) == 0 {
			errs = append(errs, fmt.Errorf("%s needs paths or topics to select its documents", at))
		}
		for _, g := range append(append([]string{}, sc.Paths...), sc.Exempt...) {
			if !doublestar.ValidatePattern(g) {
				errs = append(errs, fmt.Errorf("%s: invalid glob %q", at, g))
			}
		}
		if sc.Demote < 0 || sc.Demote > 1 {
			errs = append(errs, fmt.Errorf("%s.demote must be > 0 and ≤ 1, got %g", at, sc.Demote))
		}
	}
	return errs
}

// Dense modes.
const (
	DenseAuto = "auto"
	DenseOff  = "off"
)

// Scripts holds scriptorium settings.
type Scripts struct {
	DefaultRuntime string `toml:"default_runtime"`
	CatalogSplitAt int    `toml:"catalog_split_at"`
}

// Projects holds project lifecycle settings.
type Projects struct {
	StaleAfter     Duration `toml:"stale_after"`
	AdhocRetention Duration `toml:"adhoc_retention"`
}

// Gates holds gate-runner settings.
type Gates struct {
	EditBudget    Duration `toml:"edit_budget"`
	StopMaxBlocks int      `toml:"stop_max_blocks"`
}

// Hooks holds hook toggles.
type Hooks struct {
	StopNudge              string `toml:"stop_nudge"`
	PreEditContext         bool   `toml:"pre_edit_context"`
	SessionStartGardenAuto bool   `toml:"session_start_garden_auto"`
	// OwnerGuard refuses changes to user-stated documents, gates that stop
	// blocking and Bash writes to generated files (docs/spec/08 §4.2). Off
	// by default.
	OwnerGuard bool `toml:"owner_guard"`
	// Wire lets Strata write its hooks and permission allowlist into
	// .claude/settings.json; `init --no-hooks` stores false.
	Wire bool `toml:"wire"`
}

// Garden holds gardener settings.
type Garden struct {
	Forge          string   `toml:"forge"`
	BranchPrefix   string   `toml:"branch_prefix"`
	Escalate       []string `toml:"escalate"`
	BenchTolerance float64  `toml:"bench_tolerance"`
	// OrphanMinAgeDays keeps young shards out of fix-orphan (D-033).
	OrphanMinAgeDays int `toml:"orphan_min_age_days"`
	// WriteTimeSince is the date (YYYY-MM-DD) the instance adopted
	// write-time completeness (docs/spec/14). Shards created on or after it
	// skip D-033's age gate (D-038); "" treats every shard as legacy.
	WriteTimeSince string `toml:"write_time_since"`
	// Retirement (docs/spec/14 §6, D-037): superseded shards are archived
	// this many days after their last update; draft and deprecated shards
	// older than AgingDays become questions.
	SupersededGraceDays int `toml:"superseded_grace_days"`
	AgingDays           int `toml:"aging_days"`
	// LocalMerge = "ff" lets `garden finish` fast-forward the default branch
	// in an instance without an origin remote (D-039); "" keeps the branch.
	LocalMerge string `toml:"local_merge"`
	// SourceDrift plans reverify-drift tasks for shards whose `kind: file`
	// sources changed after their `at` date or vanished (07 §2).
	SourceDrift bool `toml:"source_drift"`
	// Conflict detection (07 §2, resolve-conflict): two statements are the
	// same claim when they share at least ConflictMinSharedWords content
	// words and either differ in at most ConflictMaxWordDiff, or one holds
	// all the other's words plus at most ConflictMaxExtraWords.
	ConflictMinSharedWords int `toml:"conflict_min_shared_words"`
	ConflictMaxWordDiff    int `toml:"conflict_max_word_diff"`
	ConflictMaxExtraWords  int `toml:"conflict_max_extra_words"`
	// LeaseTTL is the heartbeat age after which a run is lost (07 §9.2).
	LeaseTTL Duration `toml:"lease_ttl"`
	// MaxAttempts bounds resumes before a run is marked stuck (07 §9.3).
	MaxAttempts int `toml:"max_attempts"`
	// Headless runs (07 §9.4, D-031, D-032).
	AutoLaunch   string   `toml:"auto_launch"` // off | on
	Model        string   `toml:"model"`
	Effort       string   `toml:"effort"`
	Agent        string   `toml:"agent"` // Claude Code agent for headless runs ("" = none)
	MaxRun       Duration `toml:"max_run"`
	MaxOpenPRs   int      `toml:"max_open_prs"`
	LaunchPerDay int      `toml:"launch_per_day"`
	// Garden debt thresholds (docs/spec/07 §9.1).
	DebtInboxDays int `toml:"debt_inbox_days"`
	DebtTasks     int `toml:"debt_tasks"`
	DebtDays      int `toml:"debt_days"`
	// Checks are instance-defined commands run when the plan is written
	// (`[[garden.checks]]`, 07 §2); a failing one becomes an instance-check task.
	Checks []Check `toml:"checks"`
	// Scriptify bounds the scriptify tasks (`[garden.scriptify]`).
	Scriptify Scriptify `toml:"scriptify"`
}

// Check is one `[[garden.checks]]` entry: a command run with `sh -c` in the
// instance root. A non-zero exit or a timeout plans an instance-check task.
type Check struct {
	Name     string   `toml:"name"`     // slug, unique
	Run      string   `toml:"run"`      // shell command
	Priority string   `toml:"priority"` // low | medium | high (the task's risk)
	Note     string   `toml:"note"`     // what the gardener should do when it fails
	Timeout  Duration `toml:"timeout"`
}

// DefaultCheckTimeout bounds a garden check that sets no timeout.
var DefaultCheckTimeout = Duration{Seconds: 600}

var checkName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Telemetry holds local telemetry settings.
type Telemetry struct {
	Retention    Duration `toml:"retention"`
	Enabled      bool     `toml:"enabled"`
	StoreQueries bool     `toml:"store_queries"`
}

// Module declares another repository's notes as a read-only module of this
// instance (docs/spec/15-modules.md). The pinned commit is in modules.lock.
type Module struct {
	Direct      bool   `toml:"direct,omitempty"` // Trusted local index, including unexported notes.
	Live        bool   `toml:"live,omitempty"`   // Search this trusted local store directly, without a snapshot.
	Description string `toml:"description,omitempty"`
	Name        string `toml:"name"`
	Path        string `toml:"path"` // the provider's checkout: absolute, ~/… or relative to this root
	// Paths keeps only the exported files these globs match (empty = all).
	Paths []string `toml:"paths"`
}

// Export lists what this instance hands to repositories that declare it as a
// module: globs under paths.knowledge. Empty (the default) refuses them all.
type Export struct {
	Paths []string `toml:"paths"`
}

// ModuleLocal and ModuleAll cannot name a module: `strata search --module`
// gives them their own meaning.
const (
	ModuleLocal = "local"
	ModuleAll   = "all"
)

// IsModuleName reports whether name can name a module. It is also what keeps a
// name usable as one directory under the module cache.
func IsModuleName(name string) bool {
	return scopeNameRE.MatchString(name) && !oneOf(name, ModuleLocal, ModuleAll)
}

// validateModules checks the [[modules]] entries and the [export] globs.
func (c *Config) validateModules() []error {
	var errs []error
	seen := map[string]bool{}
	for i, m := range c.Modules {
		at := fmt.Sprintf("modules[%d]", i)
		switch {
		case !IsModuleName(m.Name):
			errs = append(errs, fmt.Errorf("%s.name must match %s and not be local or all, got %q", at, scopeNameRE, m.Name))
		case seen[m.Name]:
			errs = append(errs, fmt.Errorf("%s.name %q is declared twice", at, m.Name))
		}
		seen[m.Name] = true
		if m.Path == "" {
			errs = append(errs, fmt.Errorf("%s needs the path of the other repository", at))
		}
	}
	for i, m := range c.Modules {
		if m.Direct && (!m.Live || len(m.Paths) != 0) {
			errs = append(errs, fmt.Errorf("modules[%d]: direct access requires live = true and no include paths", i))
		}
		for _, g := range m.Paths {
			if !doublestar.ValidatePattern(g) {
				errs = append(errs, fmt.Errorf("modules[%d]: invalid glob %q", i, g))
			}
		}
	}
	return append(errs, c.validateExport()...)
}

// validateExport checks the [export] globs. A provider's are checked by the
// consumer too: an invalid export hands out nothing.
func (c *Config) validateExport() []error {
	var errs []error
	for _, g := range c.Export.Paths {
		if !doublestar.ValidatePattern(g) || !strings.HasPrefix(g, c.Paths.Knowledge+"/") {
			errs = append(errs, fmt.Errorf("export.paths must be globs under %s/, got %q", c.Paths.Knowledge, g))
		}
	}
	return errs
}

// Default returns the compiled-in defaults.
func Default() Config {
	return Config{
		Engine: Engine{MinVersion: "0.1.0"},
		Paths:  Paths{Knowledge: "knowledge", Scripts: "scripts", Projects: "projects", Skills: []string{".claude/skills"}},
		Knowledge: Knowledge{
			MaxBodyLines: 120, MaxBodyBytes: 6144, MaxSummary: 160, MaxTitle: 80, MaxSections: 6, MaxLinks: 30,
			ReviewAfter: map[string]Duration{
				"fact": Days(180), "gotcha": Days(365), "howto": Days(180), "reference": Days(90),
				"standard": Days(365), "glossary": Days(365), "correction": Days(365),
			},
			ColdAfter: Days(180),
		},
		Search: Search{
			DefaultLimit: 10,
			Weights:      map[string]float64{"title": 10, "aliases": 8, "summary": 5, "tags": 4, "headings": 3, "body": 1},
			KindBoost:    map[string]float64{"shard": 1.0, "playbook": 1.0, "script": 1.0, "hub": 0.6, "project": 0.9, "inbox": 0.8, "question": 0.7},
			Synonyms:     ".strata/synonyms.txt",
			Dense:        DenseAuto,
			ScopeDemote:  0.5,
			DriftCheck:   true,
		},
		Scripts:  Scripts{DefaultRuntime: "go", CatalogSplitAt: 50},
		Projects: Projects{StaleAfter: Days(30), AdhocRetention: Days(30)},
		Gates:    Gates{StopMaxBlocks: 3, EditBudget: Duration{Seconds: 2}},
		Hooks:    Hooks{PreEditContext: true, StopNudge: "once", SessionStartGardenAuto: true, Wire: true},
		Garden: Garden{
			Forge: "auto", BranchPrefix: "garden/", BenchTolerance: 0.02, OrphanMinAgeDays: 30, SupersededGraceDays: 30, AgingDays: 90, LeaseTTL: Duration{Seconds: 1800}, MaxAttempts: 3,
			AutoLaunch: "off", SourceDrift: true, Model: "opus", Effort: "medium", Agent: "strata:gardener", MaxRun: Duration{Seconds: 5400},
			MaxOpenPRs: 1, LaunchPerDay: 1, DebtInboxDays: 3, DebtTasks: 10, DebtDays: 7, ConflictMinSharedWords: 3, ConflictMaxWordDiff: 1, ConflictMaxExtraWords: 3,
			Scriptify: Scriptify{MinRepeats: 10, MinSessions: 3, MinDays: 3, MinLength: 20, MaxTasks: 5, Skip: DefaultScriptifySkip()},
		},
		Dupes:     Dupes{DenseThreshold: 0.88, DenseAdvisory: 0.75, MaxDenseTasks: 10},
		Telemetry: Telemetry{Enabled: true, Retention: Days(30), StoreQueries: true},
	}
}

// Instance is a discovered instance: its root directory and configuration.
type Instance struct {
	Root     string
	Config   Config
	Warnings []string // unknown keys and other non-fatal problems
	// FormatErr says why this release must not use the notes (CheckFormat).
	// Only OpenAnyFormat returns an instance that has it set.
	FormatErr error
}

// Path joins elements onto the instance root.
func (i *Instance) Path(elem ...string) string {
	return filepath.Join(append([]string{i.Root}, elem...)...)
}

// Discover walks up from start to the nearest directory holding
// .strata/config.toml.
func Discover(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", start, err)
	}
	for {
		if fi, err := os.Stat(filepath.Join(dir, Dir, File)); err == nil && !fi.IsDir() {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fail.New(fail.NotInstance, "run `strata init` here, or pass --root", "not a strata instance (no %s/%s found above %s)", Dir, File, start)
		}
		dir = parent
	}
}

// Open discovers (when root is empty, from cwd) and loads an instance. It
// refuses notes of a format this release does not know, so every command that
// opens an instance stops before it reads or writes one.
func Open(root, cwd string) (*Instance, error) {
	inst, err := OpenAnyFormat(root, cwd)
	if err != nil {
		return nil, err
	}
	if inst.FormatErr != nil {
		return nil, inst.FormatErr
	}
	return inst, nil
}

// ErrMissingConfig distinguishes an absent instance from invalid TOML.
var ErrMissingConfig = errors.New("not a strata instance")

// OpenAnyFormat is Open for callers that only report on the instance: they
// must check FormatErr before they touch a note, the index or any other file.
func OpenAnyFormat(root, cwd string) (*Instance, error) {
	var err error
	if root == "" {
		root, err = Discover(cwd)
		if err != nil {
			return nil, err
		}
	} else if root, err = filepath.Abs(root); err != nil {
		return nil, fmt.Errorf("resolve root: %w", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, Dir, File)) //nolint:gosec // G304: path is the instance's own config under the chosen root
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fail.New(fail.NotInstance, "run `strata init`", "%w: %s/%s missing in %s", ErrMissingConfig, Dir, File, root)
		}
		return nil, fmt.Errorf("read config: %w", err)
	}
	formatErr := CheckFormat(root)
	cfg, warnings, err := Parse(raw)
	if err != nil {
		if formatErr != nil { // a newer format may bring settings this release rejects
			return nil, formatErr
		}
		return nil, fail.Wrap(fail.NotInstance, "fix .strata/config.toml (see docs/spec/09-cli.md §6)", err)
	}
	return &Instance{Root: root, Config: cfg, Warnings: warnings, FormatErr: formatErr}, nil
}

// Parse decodes config TOML over the defaults and validates it. Unknown keys
// are returned as warnings, not errors.
func Parse(raw []byte) (Config, []string, error) {
	cfg := Default()
	var warnings []string
	dec := toml.NewDecoder(bytes.NewReader(raw)).DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		var strict *toml.StrictMissingError
		if !errors.As(err, &strict) {
			var de *toml.DecodeError
			if errors.As(err, &de) {
				row, col := de.Position()
				return Config{}, nil, fmt.Errorf("config.toml:%d:%d: %s", row, col, de.Error())
			}
			return Config{}, nil, fmt.Errorf("config.toml: %w", err)
		}
		warnings = unknownKeys(strict)
	}
	cfg.Garden.defaultChecks()
	if err := cfg.Validate(); err != nil {
		return Config{}, nil, err
	}
	return cfg, warnings, nil
}

// UnknownKey starts the warning for a key this release does not have.
const UnknownKey = "unknown config key: "

// unknownKeys words one warning per key the config does not have, and one for
// the whole of a removed [federation].
func unknownKeys(strict *toml.StrictMissingError) []string {
	warnings := make([]string, 0, len(strict.Errors))
	for _, e := range strict.Errors {
		w := UnknownKey + strings.Join(e.Key(), ".")
		if e.Key()[0] == "federation" {
			w = FederationRemoved
		}
		warnings = append(warnings, w)
	}
	sort.Strings(warnings)
	return slices.Compact(warnings)
}

// ParseExport reads only what decides an export: the knowledge directory and
// the export globs, which must be valid. The other settings, valid here or not,
// are left alone.
func ParseExport(raw []byte) (Config, error) {
	var in struct {
		Paths struct {
			Knowledge string `toml:"knowledge"`
		} `toml:"paths"`
		Export Export `toml:"export"`
	}
	in.Paths.Knowledge = Default().Paths.Knowledge
	if err := toml.Unmarshal(raw, &in); err != nil {
		return Config{}, fmt.Errorf("config.toml: %w", err)
	}
	cfg := Config{Paths: Paths{Knowledge: in.Paths.Knowledge}, Export: in.Export}
	return cfg, errors.Join(cfg.validateExport()...)
}

// Validate checks value ranges and enumerations.
func (c *Config) Validate() error {
	var errs []error
	positive := map[string]int{
		"knowledge.max_body_lines": c.Knowledge.MaxBodyLines, "knowledge.max_body_bytes": c.Knowledge.MaxBodyBytes,
		"knowledge.max_summary": c.Knowledge.MaxSummary, "knowledge.max_title": c.Knowledge.MaxTitle,
		"search.default_limit": c.Search.DefaultLimit, "scripts.catalog_split_at": c.Scripts.CatalogSplitAt,
		"gates.stop_max_blocks": c.Gates.StopMaxBlocks,
	}
	for _, k := range sortedKeys(positive) {
		if positive[k] <= 0 {
			errs = append(errs, fmt.Errorf("%s must be > 0", k))
		}
	}
	if !oneOf(c.Search.Dense, DenseAuto, DenseOff) {
		errs = append(errs, fmt.Errorf("search.dense must be auto|off, got %q", c.Search.Dense))
	}
	if !oneOf(c.Hooks.StopNudge, "once", "off") {
		errs = append(errs, fmt.Errorf("hooks.stop_nudge must be once|off, got %q", c.Hooks.StopNudge))
	}
	errs = append(errs, c.Search.validateScopes()...)
	if c.Search.ModuleLimit < 0 || c.Search.ModuleLimit > 200 {
		errs = append(errs, errors.New("search.module_limit must be between 0 and 200"))
	}
	errs = append(errs, c.validateModules()...)
	errs = append(errs, c.Garden.validate()...)
	errs = append(errs, c.Dupes.validate()...)
	if !oneOf(c.Scripts.DefaultRuntime, "go", "python", "rust", "typescript", "bash") {
		errs = append(errs, fmt.Errorf("scripts.default_runtime unsupported: %q", c.Scripts.DefaultRuntime))
	}
	for _, p := range []string{c.Paths.Knowledge, c.Paths.Scripts, c.Paths.Projects} {
		if p == "" || filepath.IsAbs(p) || strings.HasPrefix(filepath.Clean(p), "..") {
			errs = append(errs, fmt.Errorf("paths must be relative and inside the instance, got %q", p))
		}
	}
	return errors.Join(errs...)
}

// validate checks the [dupes] table.
func (d *Dupes) validate() []error {
	var errs []error
	if t := d.DenseThreshold; t != 0 && (t < 0.5 || t > 1) {
		errs = append(errs, fmt.Errorf("dupes.dense_threshold must be 0 (off) or between 0.5 and 1, got %g", t))
	}
	if a := d.DenseAdvisory; a != 0 && (a < 0.5 || a > 1) {
		errs = append(errs, fmt.Errorf("dupes.dense_advisory must be 0 (off) or between 0.5 and 1, got %g", a))
	} else if a > d.DenseThreshold && d.DenseThreshold > 0 {
		errs = append(errs, fmt.Errorf("dupes.dense_advisory (%g) must not exceed dupes.dense_threshold (%g)", a, d.DenseThreshold))
	}
	if d.MaxDenseTasks < 0 {
		errs = append(errs, fmt.Errorf("dupes.max_dense_tasks must be >= 0, got %d", d.MaxDenseTasks))
	}
	return errs
}

// validate checks the [garden.scriptify] table.
func (s *Scriptify) validate() []error {
	var errs []error
	for _, kv := range []struct {
		k      string
		v, min int
	}{
		{"min_repeats", s.MinRepeats, 1},
		{"min_sessions", s.MinSessions, 1},
		{"min_days", s.MinDays, 1},
		{"min_length", s.MinLength, 0},
		{"max_tasks", s.MaxTasks, 0},
	} {
		if kv.v < kv.min {
			errs = append(errs, fmt.Errorf("garden.scriptify.%s must be >= %d, got %d", kv.k, kv.min, kv.v))
		}
	}
	return errs
}

// validate checks the [garden] table.
func (g *Garden) validate() []error {
	var errs []error
	for _, kv := range []struct {
		k string
		v int
	}{
		{"orphan_min_age_days", g.OrphanMinAgeDays},
		{"superseded_grace_days", g.SupersededGraceDays},
		{"debt_inbox_days", g.DebtInboxDays},
		{"debt_days", g.DebtDays},
		{"conflict_max_word_diff", g.ConflictMaxWordDiff},
		{"conflict_max_extra_words", g.ConflictMaxExtraWords},
	} {
		if kv.v < 0 {
			errs = append(errs, fmt.Errorf("garden.%s must be >= 0, got %d", kv.k, kv.v))
		}
	}
	if g.ConflictMinSharedWords < 1 {
		errs = append(errs, fmt.Errorf("garden.conflict_min_shared_words must be >= 1, got %d", g.ConflictMinSharedWords))
	}
	if g.AgingDays < 1 {
		errs = append(errs, fmt.Errorf("garden.aging_days must be >= 1, got %d", g.AgingDays))
	}
	if !oneOf(g.LocalMerge, "", "off", "ff") {
		errs = append(errs, fmt.Errorf("garden.local_merge must be off|ff, got %q", g.LocalMerge))
	}
	if v := g.WriteTimeSince; v != "" {
		if _, err := time.Parse(time.DateOnly, v); err != nil {
			errs = append(errs, fmt.Errorf("garden.write_time_since must be YYYY-MM-DD, got %q", v))
		}
	}
	if g.DebtTasks < 1 {
		errs = append(errs, fmt.Errorf("garden.debt_tasks must be >= 1, got %d", g.DebtTasks))
	}
	if !oneOf(g.AutoLaunch, "off", "on") {
		errs = append(errs, fmt.Errorf("garden.auto_launch must be off|on, got %q", g.AutoLaunch))
	}
	if !oneOf(g.Effort, "low", "medium", "high", "xhigh", "max") {
		errs = append(errs, fmt.Errorf("garden.effort must be low|medium|high|xhigh|max, got %q", g.Effort))
	}
	if !oneOf(g.Forge, "auto", "github", "forgejo") {
		errs = append(errs, fmt.Errorf("garden.forge must be auto|github|forgejo, got %q", g.Forge))
	}
	errs = append(errs, g.Scriptify.validate()...)
	return append(errs, g.validateChecks()...)
}

// defaultChecks fills each check's timeout and priority when unset.
func (g *Garden) defaultChecks() {
	for i := range g.Checks {
		c := &g.Checks[i]
		if c.Timeout.Seconds == 0 {
			c.Timeout = DefaultCheckTimeout
		}
		if c.Priority == "" {
			c.Priority = "medium"
		}
	}
}

// validateChecks checks the [[garden.checks]] entries.
func (g *Garden) validateChecks() []error {
	var errs []error
	seen := map[string]bool{}
	for i, c := range g.Checks {
		at := fmt.Sprintf("garden.checks[%d]", i)
		switch {
		case !checkName.MatchString(c.Name):
			errs = append(errs, fmt.Errorf("%s.name must be a slug (a-z, 0-9, -), got %q", at, c.Name))
		case seen[c.Name]:
			errs = append(errs, fmt.Errorf("%s.name %q is not unique", at, c.Name))
		}
		seen[c.Name] = true
		if strings.TrimSpace(c.Run) == "" {
			errs = append(errs, fmt.Errorf("%s.run is required", at))
		}
		if !oneOf(c.Priority, "low", "medium", "high") {
			errs = append(errs, fmt.Errorf("%s.priority must be low|medium|high, got %q", at, c.Priority))
		}
	}
	return errs
}

func oneOf(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
