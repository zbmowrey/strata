package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
)

func TestDefaultsValid(t *testing.T) {
	t.Parallel()
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Knowledge.ReviewAfter["reference"].DaysCount() != 90 || c.Gates.EditBudget.D().Seconds() != 2 {
		t.Fatal("defaults")
	}
}

func TestParseGardenChecks(t *testing.T) {
	t.Parallel()
	cfg, warns, err := Parse([]byte(`
[[garden.checks]]
name = "retrieval-gates"
run = "strata bench retrieval --suite gates"
timeout = "20m"
priority = "high"
note = "a content change degraded search"
[[garden.checks]]
name = "lint-labels"
run = "make labels"
`))
	if err != nil || len(warns) != 0 {
		t.Fatal(err, warns)
	}
	c := cfg.Garden.Checks
	if len(c) != 2 || c[0].Name != "retrieval-gates" || c[0].Timeout.String() != "20m" || c[0].Priority != "high" || c[0].Note == "" {
		t.Fatalf("checks %+v", c)
	}
	if c[1].Timeout != DefaultCheckTimeout || c[1].Timeout.String() != "10m" || c[1].Priority != "medium" || c[1].Note != "" {
		t.Errorf("defaults %+v", c[1])
	}
	if len(Default().Garden.Checks) != 0 {
		t.Error("checks default to none")
	}
	for raw, want := range map[string]string{
		"[[garden.checks]]\nrun = \"true\"\n":                                                          "name must be a slug",
		"[[garden.checks]]\nname = \"Bad Name\"\nrun = \"true\"\n":                                     "name must be a slug",
		"[[garden.checks]]\nname = \"a\"\n":                                                            "run is required",
		"[[garden.checks]]\nname = \"a\"\nrun = \"true\"\npriority = \"urgent\"\n":                     "priority must be low|medium|high",
		"[[garden.checks]]\nname = \"a\"\nrun = \"x\"\n[[garden.checks]]\nname = \"a\"\nrun = \"y\"\n": "not unique",
		"[[garden.checks]]\nname = \"a\"\nrun = \"x\"\ntimeout = \"soon\"\n":                           "invalid duration",
	} {
		if _, _, err := Parse([]byte(raw)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err %v, want %q", raw, err, want)
		}
	}
}

func TestParseOverridesAndWarnings(t *testing.T) {
	t.Parallel()
	cfg, warns, err := Parse([]byte(`
[knowledge]
max_body_lines = 200
review_after = { fact = "30d" }
bogus = 1
[search]
weights = { title = 20 }
dense = "auto"
[hooks]
stop_nudge = "off"
[garden]
local_merge = "ff"
write_time_since = "2026-11-28"
[mystery]
x = 1
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Knowledge.MaxBodyLines != 200 || cfg.Knowledge.MaxBodyBytes != 6144 {
		t.Errorf("override/default mix wrong: %+v", cfg.Knowledge)
	}
	if cfg.Knowledge.ReviewAfter["fact"].DaysCount() != 30 || cfg.Hooks.StopNudge != "off" {
		t.Errorf("parsed %+v", cfg)
	}
	if cfg.Search.Dense != DenseAuto || Default().Search.Dense != DenseAuto {
		t.Errorf("search.dense = %q (default %q)", cfg.Search.Dense, Default().Search.Dense)
	}
	if g := cfg.Garden; g.LocalMerge != "ff" || g.WriteTimeSince != "2026-11-28" || g.SupersededGraceDays != 30 || g.AgingDays != 90 || !g.SourceDrift {
		t.Errorf("garden retirement/merge keys: %+v", g)
	}
	if len(warns) != 2 || !strings.Contains(strings.Join(warns, ","), "knowledge.bogus") {
		t.Errorf("warnings = %v", warns)
	}
}

// An old config that still has [federation] loads, with one warning that names
// modules, whatever the table holds.
func TestParseRemovedFederation(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"[federation]\n",
		"[federation]\nmembers = []\n",
		"[federation]\nmembers = [{ name = \"api\", path = \"~/code/api\" }, { name = \"web\", path = \"~/code/web\" }]\nextra = 1\n",
		"[[federation.members]]\nname = \"api\"\n[[federation.members]]\nname = \"web\"\n",
	} {
		cfg, warns, err := Parse([]byte(src + "[search]\ndefault_limit = 7\n"))
		if err != nil || cfg.Search.DefaultLimit != 7 {
			t.Fatalf("%q: limit %d, %v", src, cfg.Search.DefaultLimit, err)
		}
		if len(warns) != 1 || warns[0] != FederationRemoved || !strings.Contains(warns[0], "[[modules]]") {
			t.Errorf("%q: warnings = %q", src, warns)
		}
	}
}

func TestParseErrors(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"[knowledge\n",
		"[hooks]\nstop_nudge = \"loud\"\n",
		"[garden]\nforge = \"svn\"\n",
		"[scripts]\ndefault_runtime = \"cobol\"\n",
		"[knowledge]\nmax_body_lines = 0\n",
		"[paths]\nknowledge = \"../x\"\n",
		"[knowledge]\ncold_after = \"soon\"\n",
		"[search]\ndefault_limit = \"ten\"\n",
		"[garden]\nlocal_merge = \"rebase\"\n",
		"[search]\ndense = \"on\"\n",
		"[garden]\naging_days = 0\n",
		"[garden]\nsuperseded_grace_days = -1\n",
		"[garden]\nwrite_time_since = \"last week\"\n",
	} {
		if _, _, err := Parse([]byte(src)); err == nil {
			t.Errorf("Parse(%q) succeeded", src)
		}
	}
}

func TestDuration(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"180d": "180d", "2w": "2w", "14d": "2w", "36h": "36h", "90m": "90m", "5s": "5s", "never": "0", "0": "0", "86400s": "1d"} {
		d, err := ParseDuration(in)
		if err != nil || d.String() != want {
			t.Errorf("ParseDuration(%q) = %v, %v; want %s", in, d, err, want)
		}
	}
	for _, bad := range []string{"", "d", "-1d", "1y", "x1d"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("ParseDuration(%q) succeeded", bad)
		}
	}
	b, _ := Days(7).MarshalText()
	if string(b) != "1w" {
		t.Errorf("marshal %s", b)
	}
}

func TestDiscoverAndOpen(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(deep, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := Open("", deep); fail.CodeOf(err) != fail.NotInstance {
		t.Fatalf("want NotInstance, got %v", err)
	}
	if _, err := Open(root, ""); fail.CodeOf(err) != fail.NotInstance {
		t.Fatalf("explicit root without config: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, Dir), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, Dir, File), []byte("[unknown]\nk=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inst, err := Open("", deep)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(root)
	got, _ := filepath.EvalSymlinks(inst.Root)
	if got != want || len(inst.Warnings) != 1 || inst.Path("x") != filepath.Join(inst.Root, "x") {
		t.Fatalf("inst %+v", inst)
	}
	if err := os.WriteFile(filepath.Join(root, Dir, File), []byte("[hooks]\nstop_nudge = 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root, ""); fail.CodeOf(err) != fail.NotInstance {
		t.Fatalf("invalid config: %v", err)
	}
}

func TestParseSearchScopes(t *testing.T) {
	t.Parallel()
	cfg, warns, err := Parse([]byte(`
[search]
scope_demote = 0.6
[[search.scopes]]
name = "tube"
paths = ["knowledge/code/tube/**"]
topics = ["tube"]
exempt = ["knowledge/code/tube/overview.md"]
terms = ["tube", "yt-dlp"]
repos = ["~/code/tube"]
demote = 0.4
[[search.scopes]]
name = "shelf"
topics = ["shelf"]
`))
	if err != nil || len(warns) != 0 {
		t.Fatal(err, warns)
	}
	s := cfg.Search
	if s.ScopeDemote != 0.6 || len(s.Scopes) != 2 || s.Scopes[0].Demote != 0.4 || s.Scopes[0].Terms[1] != "yt-dlp" || s.Scopes[0].Repos[0] != "~/code/tube" || s.Scopes[1].Demote != 0 {
		t.Fatalf("scopes %+v", s)
	}
	if d := Default().Search; d.ScopeDemote != 0.5 || len(d.Scopes) != 0 {
		t.Errorf("defaults %+v", d)
	}
	for raw, want := range map[string]string{
		"[search]\nscope_demote = 0\n":                                                                           "search.scope_demote must be",
		"[search]\nscope_demote = 1.5\n":                                                                         "search.scope_demote must be",
		"[[search.scopes]]\npaths = [\"a/**\"]\n":                                                                "name must match",
		"[[search.scopes]]\nname = \"Tube App\"\npaths = [\"a/**\"]\n":                                           "name must match",
		"[[search.scopes]]\nname = \"fleet\"\npaths = [\"a/**\"]\n":                                              "is reserved",
		"[[search.scopes]]\nname = \"all\"\ntopics = [\"a\"]\n":                                                  "is reserved",
		"[[search.scopes]]\nname = \"a\"\ntopics = [\"a\"]\n[[search.scopes]]\nname = \"a\"\ntopics = [\"b\"]\n": "declared twice",
		"[[search.scopes]]\nname = \"a\"\nterms = [\"a\"]\n":                                                     "needs paths or topics",
		"[[search.scopes]]\nname = \"a\"\npaths = [\"a/[\"]\n":                                                   "invalid glob",
		"[[search.scopes]]\nname = \"a\"\npaths = [\"a/**\"]\nexempt = [\"{\"]\n":                                "invalid glob",
		"[[search.scopes]]\nname = \"a\"\npaths = [\"a/**\"]\ndemote = 2\n":                                      "demote must be",
	} {
		if _, _, err := Parse([]byte(raw)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err %v, want %q", raw, err, want)
		}
	}
}

func TestParseDupesAndScriptify(t *testing.T) {
	t.Parallel()
	d := Default()
	if d.Dupes.DenseThreshold != 0.88 || d.Dupes.DenseAdvisory != 0.75 || d.Dupes.MaxDenseTasks != 10 {
		t.Fatalf("dupes defaults: %+v", d.Dupes)
	}
	s := d.Garden.Scriptify
	if s.MinRepeats != 10 || s.MinSessions != 3 || s.MinDays != 3 || s.MinLength != 20 || s.MaxTasks != 5 {
		t.Fatalf("scriptify defaults: %+v", s)
	}
	for _, tok := range []string{"cd", "ls", "cat", "git", "grep", "rg", "find", "echo", "sed", "head", "tail", "strata", "go", "python3"} {
		if !slices.Contains(s.Skip, tok) {
			t.Errorf("default skip list lacks %q", tok)
		}
	}
	cfg, warns, err := Parse([]byte(`
[dupes]
dense_threshold = 0.93
max_dense_tasks = 3
[garden.scriptify]
min_repeats = 25
min_sessions = 4
min_days = 5
min_length = 0
max_tasks = 2
skip = ["cd", "kubectl"]
`))
	if err != nil || len(warns) != 0 {
		t.Fatal(err, warns)
	}
	if cfg.Dupes.DenseThreshold != 0.93 || cfg.Dupes.MaxDenseTasks != 3 {
		t.Errorf("dupes: %+v", cfg.Dupes)
	}
	if g := cfg.Garden.Scriptify; g.MinRepeats != 25 || g.MinSessions != 4 || g.MinDays != 5 || g.MinLength != 0 || g.MaxTasks != 2 || !slices.Equal(g.Skip, []string{"cd", "kubectl"}) {
		t.Errorf("scriptify: %+v", g)
	}
	if cfg, _, err := Parse([]byte("[dupes]\ndense_threshold = 0\n")); err != nil || cfg.Dupes.DenseThreshold != 0 {
		t.Errorf("0 turns the dense signal off: %v %+v", err, cfg.Dupes)
	}
	for raw, want := range map[string]string{
		"[dupes]\ndense_threshold = 0.3\n":          "dupes.dense_threshold must be 0 (off) or between 0.5 and 1",
		"[dupes]\ndense_threshold = 1.2\n":          "dupes.dense_threshold must be 0 (off) or between 0.5 and 1",
		"[dupes]\ndense_advisory = 0.3\n":           "dupes.dense_advisory must be 0 (off) or between 0.5 and 1",
		"[dupes]\ndense_advisory = 0.9\n":           "dupes.dense_advisory (0.9) must not exceed dupes.dense_threshold (0.88)",
		"[dupes]\nmax_dense_tasks = -1\n":           "dupes.max_dense_tasks must be >= 0",
		"[garden.scriptify]\nmin_repeats = 0\n":     "garden.scriptify.min_repeats must be >= 1",
		"[garden.scriptify]\nmin_sessions = 0\n":    "garden.scriptify.min_sessions must be >= 1",
		"[garden.scriptify]\nmin_days = 0\n":        "garden.scriptify.min_days must be >= 1",
		"[garden.scriptify]\nmin_length = -1\n":     "garden.scriptify.min_length must be >= 0",
		"[garden.scriptify]\nmax_tasks = -1\n":      "garden.scriptify.max_tasks must be >= 0",
		"[garden]\nconflict_min_shared_words = 0\n": "garden.conflict_min_shared_words must be >= 1",
		"[garden]\nconflict_max_word_diff = -1\n":   "garden.conflict_max_word_diff must be >= 0",
		"[garden]\nconflict_max_extra_words = -1\n": "garden.conflict_max_extra_words must be >= 0",
	} {
		if _, _, err := Parse([]byte(raw)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err %v, want %q", raw, err, want)
		}
	}
}
