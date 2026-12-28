package cli

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/gitenv"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/search"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// note is a minimal valid shard.
func note(id, title, extra string) string {
	return "---\nid: " + id + "\ntitle: " + title + "\ntype: decision\nsummary: " + title + "\nstatus: active\ntrust: user-stated\ncreated: 2026-11-01\nupdated: 2026-11-01\ntags: []\n---\n" + title + ". " + extra + "\n"
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "commit.gpgsign=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
	cmd.Env = gitenv.Clean(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	gitIn(t, dir, "add", "-A", "-f")
	gitIn(t, dir, "commit", "-q", "-m", msg)
}

const exportOps = "[export]\npaths = [\"knowledge/ops/**\"]\n"

// moduleFixture returns a consumer that declares module "pool" and its
// provider, a git repository exporting knowledge/ops/** only.
func moduleFixture(t *testing.T, export string) (consumer, provider string) {
	t.Helper()
	provider = t.TempDir()
	for p, body := range map[string]string{
		".strata/config.toml":                export,
		"knowledge/ops/restore-zamboni.md":   note("restore-zamboni", "Restore the zamboni ledger", "Use the nightly copy."),
		"knowledge/ops/shared-id.md":         note("shared-id", "Provider version of the zamboni shared note", ""),
		"knowledge/ops/_drafts/hidden.md":    note("hidden", "Hidden zamboni draft", ""),
		"knowledge/people/zamboni-roster.md": note("zamboni-roster", "Zamboni roster of people", ""),
		"knowledge/_private/zamboni-pay.md":  note("zamboni-pay", "Zamboni pay", ""),
		"scripts/ops/zamboni/main.sh":        "echo hi\n",
	} {
		testutil.WriteFile(t, provider, p, body)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(provider, "knowledge", "ops", "link.md")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, provider, "init", "-q", "-b", "main")
	commitAll(t, provider, "one")
	consumer = t.TempDir()
	testutil.WriteFile(t, consumer, ".strata/config.toml", "[search]\ndense = \"off\"\n[[modules]]\nname = \"pool\"\npath = \""+provider+"\"\n")
	testutil.WriteFile(t, consumer, "knowledge/home/shared-id.md", note("shared-id", "Home version of the zamboni shared note", ""))
	return consumer, provider
}

// tree lists every file under dir with its content.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		raw, err := os.ReadFile(p)
		out[p] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mustRun(t *testing.T, args ...string) string {
	t.Helper()
	out, errOut, code := run(t, args...)
	if code != 0 {
		t.Fatalf("%v: code=%d %s\n%s", args, code, errOut, out)
	}
	return out
}

func TestModuleSearchAndShow(t *testing.T) {
	t.Parallel()
	home, provider := moduleFixture(t, exportOps)
	before := tree(t, provider)
	if _, errOut, code := run(t, "--root", home, "search", "--module", "pool", "zamboni"); code != fail.Usage || !strings.Contains(errOut, "strata modules sync pool") {
		t.Fatalf("unsynced: code=%d %s", code, errOut)
	}
	if out := mustRun(t, "--root", home, "modules", "sync"); !strings.Contains(out, "2 notes · 2 changed · pin moved") {
		t.Fatalf("sync: %s", out)
	}
	routed := mustRun(t, "--root", home, "search", "--module", "pool", "zamboni")
	if !strings.HasPrefix(routed, "── pool @ ") || !strings.Contains(routed, "pool:restore-zamboni") || strings.Contains(routed, "Home version") {
		t.Errorf("routed:\n%s", routed)
	}
	both := mustRun(t, "--root", home, "search", "--module", "local,pool", "zamboni", "--limit", "3")
	if !strings.HasPrefix(both, "── this repository · 1 of 1\nshared-id ") || strings.Index(both, "── pool @ ") < strings.Index(both, "shared-id ") {
		t.Errorf("grouped:\n%s", both)
	}
	// The default search never sees a module.
	if out := mustRun(t, "--root", home, "search", "zamboni"); strings.Contains(out, "pool") || strings.Contains(out, "──") {
		t.Errorf("default search:\n%s", out)
	}
	shown := mustRun(t, "--root", home, "show", "pool:shared-id", "shared-id")
	if !strings.Contains(shown, "Home version") || !strings.Contains(shown, "Provider version") || !strings.Contains(shown, "bind only work in that repository") {
		t.Errorf("show:\n%s", shown)
	}
	if _, errOut, code := run(t, "--root", home, "show", "pool:nope"); code != fail.Partial || !strings.Contains(errOut, "pool:nope") {
		t.Errorf("missing id: code=%d %s", code, errOut)
	}
	if _, errOut, code := run(t, "--root", home, "run", "pool:zamboni"); code != fail.Usage || !strings.Contains(errOut, "strata --root "+provider+" run zamboni") {
		t.Errorf("run: code=%d %s", code, errOut)
	}
	after := tree(t, provider)
	if len(after) != len(before) {
		t.Errorf("provider has %d files, had %d", len(after), len(before))
	}
	for p, body := range before {
		if after[p] != body {
			t.Errorf("provider file changed: %s", p)
		}
	}
}

func TestModuleCopiesOnlyExports(t *testing.T) {
	t.Parallel()
	home, _ := moduleFixture(t, "[export]\npaths = [\"knowledge/**\"]\n")
	mustRun(t, "--root", home, "modules", "sync")
	copied := ""
	for p, body := range tree(t, filepath.Join(home, ".strata", "cache", "modules")) {
		copied += p + "\n" + body
	}
	if !strings.Contains(copied, "zamboni-roster") {
		t.Error("an exported note is missing")
	}
	for _, leak := range []string{"zamboni-pay", "Hidden zamboni", "link.md", "main.sh"} {
		if strings.Contains(copied, leak) {
			t.Errorf("%s reached the consumer", leak)
		}
	}
}

func TestModuleNeedsConsent(t *testing.T) {
	t.Parallel()
	home, provider := moduleFixture(t, "")
	_, errOut, code := run(t, "--root", home, "modules", "sync")
	if code != fail.Usage || !strings.Contains(errOut, "exports nothing") {
		t.Fatalf("no consent: code=%d %s", code, errOut)
	}
	// An uncommitted grant does not count; a committed one does.
	testutil.WriteFile(t, provider, ".strata/config.toml", exportOps)
	if _, _, code := run(t, "--root", home, "modules", "sync"); code != fail.Usage {
		t.Fatalf("uncommitted grant accepted: code=%d", code)
	}
	commitAll(t, provider, "grant")
	mustRun(t, "--root", home, "modules", "sync")
	mustRun(t, "--root", home, "search", "--module", "all", "zamboni")
	// A withdrawn grant removes the copy at the next sync, pin or no pin.
	testutil.WriteFile(t, provider, ".strata/config.toml", "")
	commitAll(t, provider, "withdraw")
	if out := mustRun(t, "--root", home, "modules", "status"); !strings.Contains(out, "changed its exports") {
		t.Errorf("status: %s", out)
	}
	if _, _, code := run(t, "--root", home, "modules", "sync"); code != fail.Usage {
		t.Errorf("withdrawn grant: code=%d", code)
	}
	if _, err := os.Stat(filepath.Join(home, ".strata", "cache", "modules", "pool")); !os.IsNotExist(err) {
		t.Errorf("the copy survived a withdrawn grant: %v", err)
	}
}

func TestModulePinMovesOnlyOnUpdate(t *testing.T) {
	t.Parallel()
	home, provider := moduleFixture(t, exportOps)
	mustRun(t, "--root", home, "modules", "sync")
	testutil.WriteFile(t, provider, "knowledge/ops/new-blade.md", note("new-blade", "New zamboni blade", ""))
	if err := os.Remove(filepath.Join(provider, "knowledge", "ops", "restore-zamboni.md")); err != nil {
		t.Fatal(err)
	}
	commitAll(t, provider, "two")
	type status struct {
		Modules []struct {
			Behind int `json:"behind"`
			Files  int `json:"files"`
		} `json:"modules"`
	}
	var st status
	if err := json.Unmarshal([]byte(mustRun(t, "--root", home, "--format", "json", "modules", "status")), &st); err != nil || len(st.Modules) != 1 || st.Modules[0].Behind != 1 || st.Modules[0].Files != 2 {
		t.Fatalf("status: %v %+v", err, st)
	}
	if out := mustRun(t, "--root", home, "modules", "sync"); !strings.Contains(out, "1 note · 1 changed · pinned") {
		t.Errorf("a plain sync drops the deleted note and keeps the pin: %s", out)
	}
	if out := mustRun(t, "--root", home, "modules", "sync", "--update", "pool"); !strings.Contains(out, "2 notes · 1 changed · pin moved") {
		t.Errorf("update: %s", out)
	}
	if out := mustRun(t, "--root", home, "search", "--module", "pool", "zamboni"); !strings.Contains(out, "pool:new-blade") || strings.Contains(out, "restore-zamboni") {
		t.Errorf("after the update:\n%s", out)
	}
}

func TestModuleUsageErrors(t *testing.T) {
	t.Parallel()
	home, provider := moduleFixture(t, exportOps)
	for want, args := range map[string][]string{
		"no module \"nope\"":        {"search", "--module", "nope", "x"},
		"--scope fleet was removed": {"search", "--module", "pool", "--scope", "fleet", "x"},
		"\"local\" is not a module": {"modules", "sync", "local"},
	} {
		if _, errOut, code := run(t, append([]string{"--root", home}, args...)...); code != fail.Usage || !strings.Contains(errOut, want) {
			t.Errorf("%v: code=%d %s", args, code, errOut)
		}
	}
	if out := mustRun(t, "--root", provider, "modules", "exports"); out != "knowledge/ops/restore-zamboni.md\nknowledge/ops/shared-id.md\n" {
		t.Errorf("exports: %q", out)
	}
	// Narrowing the declaration makes the old copy unusable until a sync.
	mustRun(t, "--root", home, "modules", "sync")
	testutil.WriteFile(t, home, ".strata/config.toml", "[search]\ndense = \"off\"\n[[modules]]\nname = \"pool\"\npath = \""+provider+"\"\npaths = [\"knowledge/ops/shared*\"]\n")
	if _, errOut, code := run(t, "--root", home, "search", "--module", "pool", "zamboni"); code != fail.Usage || !strings.Contains(errOut, "not synced") {
		t.Errorf("narrowed: code=%d %s", code, errOut)
	}
	if out := mustRun(t, "--root", home, "modules", "sync"); !strings.Contains(out, "1 note · 1 changed") {
		t.Errorf("narrowed sync: %s", out)
	}
}

// One module that cannot be read costs only itself.
func TestModuleFailuresStayApart(t *testing.T) {
	t.Parallel()
	home, provider := moduleFixture(t, exportOps)
	testutil.WriteFile(t, home, ".strata/config.toml", "[search]\ndense = \"off\"\n[[modules]]\nname = \"bad\"\npath = \""+t.TempDir()+"\"\n[[modules]]\nname = \"pool\"\npath = \""+provider+"\"\n")
	if out, errOut, code := run(t, "--root", home, "modules", "sync"); code != fail.Usage || !strings.Contains(out, "pool @ ") || !strings.Contains(errOut, "module bad: no main branch") {
		t.Errorf("sync: code=%d %s\n%s", code, errOut, out)
	}
	if out, errOut, code := run(t, "--root", home, "show", "shared-id", "bad:x", "pool:restore-zamboni"); code != fail.Usage || !strings.Contains(out, "Home version") || !strings.Contains(out, "nightly copy") || !strings.Contains(errOut, "modules sync bad") {
		t.Errorf("show: code=%d %s\n%s", code, errOut, out)
	}
	testutil.WriteFile(t, home, ".strata/config.toml", "[search]\ndense = \"off\"\n[[modules]]\nname = \"rink\"\npath = \""+provider+"\"\n")
	if out := mustRun(t, "--root", home, "modules", "sync"); !strings.Contains(out, "removed, no longer declared: pool") || !strings.Contains(out, "rink @ ") {
		t.Errorf("renamed: %s", out)
	}
}

// Several ids of one module are one request: linked notes come once, the budget
// covers all of them, and a cut note names an id that works here.
func TestModuleShowSeveral(t *testing.T) {
	t.Parallel()
	home, provider := moduleFixture(t, exportOps)
	long := "See [[restore-zamboni]].\n\n## One\n" + strings.Repeat("ice ", 300) + "\n\n## Two\n" + strings.Repeat("rink ", 300)
	testutil.WriteFile(t, provider, "knowledge/ops/blade.md", note("blade", "Blade", long))
	commitAll(t, provider, "two")
	mustRun(t, "--root", home, "modules", "sync")
	out := mustRun(t, "--root", home, "show", "pool:blade", "pool:restore-zamboni", "--links", "1")
	if strings.Count(out, "═══ pool:blade") != 1 || strings.Count(out, "═══ pool:restore-zamboni") != 1 {
		t.Errorf("each note once:\n%s", out)
	}
	out = mustRun(t, "--root", home, "show", "pool:blade", "pool:restore-zamboni", "--budget", "200")
	if len(out) > 1600 || !strings.Contains(out, "show pool:blade#") {
		t.Errorf("budget (%d bytes):\n%s", len(out), out)
	}
	// The order given holds across stores; a note without a date is searchable.
	testutil.WriteFile(t, provider, "knowledge/ops/undated.md", "---\nid: undated\ntitle: Undated\ntype: howto\nsummary: Undated\n---\nzamboni undated\n")
	commitAll(t, provider, "three")
	mustRun(t, "--root", home, "modules", "sync", "--update")
	if out := mustRun(t, "--root", home, "search", "--module", "pool", "undated"); !strings.Contains(out, "pool:undated") {
		t.Errorf("undated:\n%s", out)
	}
	out = mustRun(t, "--root", home, "show", "pool:undated", "shared-id", "pool:blade", "--links", "1")
	first, second, third, linked := strings.Index(out, "═══ pool:undated"), strings.Index(out, "═══ shared-id"), strings.Index(out, "═══ pool:blade"), strings.Index(out, "═══ pool:restore-zamboni")
	if first != 0 || second < first || third < second || linked < third {
		t.Errorf("order %d %d %d %d:\n%s", first, second, third, linked, out)
	}
	if out := mustRun(t, "--root", home, "--format", "json", "show", "pool:blade", "--links", "1"); strings.Contains(out, "\"requested\":\"pool:\"") || strings.Count(out, "\"requested\"") != 1 {
		t.Errorf("a linked note was not requested:\n%s", out)
	}
	// This instance's note takes its part of the budget first.
	out = mustRun(t, "--root", home, "show", "shared-id", "pool:blade", "--budget", "200")
	if len(out) > 1600 || !strings.Contains(out, "Home version") || !strings.Contains(out, "show pool:blade#") {
		t.Errorf("shared budget (%d bytes):\n%s", len(out), out)
	}
}

func TestRemovingTheLastModule(t *testing.T) {
	t.Parallel()
	home, _ := moduleFixture(t, exportOps)
	mustRun(t, "--root", home, "modules", "sync")
	testutil.WriteFile(t, home, ".strata/config.toml", "[search]\ndense = \"off\"\n")
	if out := mustRun(t, "--root", home, "modules", "sync"); out != "removed, no longer declared: pool\n" {
		t.Errorf("sync: %q", out)
	}
	if _, errOut, code := run(t, "--root", home, "modules", "sync"); code != fail.Usage || !strings.Contains(errOut, "declares no modules") {
		t.Errorf("nothing to do: code=%d %s", code, errOut)
	}
}

func TestModuleDirectory(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	const original = "# keep my settings\n[search]\ndefault_limit = 4"
	testutil.WriteFile(t, home, ".strata/config.toml", original)
	call := func(args ...string) string {
		return mustRun(t, append([]string{"--root", home, "modules"}, args...)...)
	}
	if got := call(); !strings.Contains(got, "No registered modules") {
		t.Fatal(got)
	}
	if got := call("list", "--format", "json"); !strings.Contains(got, `"modules":[]`) {
		t.Fatal(got)
	}
	call("register", "tube", "../offline", "--description", "Video\n archive", "--include", "knowledge/app/*.md", "--include", "knowledge/docs/**")
	call("register", "pool", "../missing")
	if got := call("list"); got != "tube  Video archive\npool\n" || got != call() {
		t.Fatal(got)
	}
	var result struct {
		Modules []moduleEntry `json:"modules"`
	}
	if err := json.Unmarshal([]byte(call("--format", "json")), &result); err != nil || len(result.Modules) != 2 || result.Modules[0].Description != "Video archive" {
		t.Fatal(err, result)
	}
	path := filepath.Join(home, ".strata", "config.toml")
	raw, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(raw), original) || !strings.Contains(string(raw), "knowledge/docs/**") {
		t.Fatal(err, string(raw))
	}
	if _, err := os.Stat(filepath.Join(home, ".strata", "modules.lock")); !os.IsNotExist(err) {
		t.Fatal("unexpected pin", err)
	}
	for _, args := range [][]string{{"tube", "../other"}, {"local", "../other"}, {"bad", "../other", "--include", "["}, {"all", "../other"}} {
		if _, _, code := run(t, append([]string{"--root", home, "modules", "register"}, args...)...); code != fail.Usage {
			t.Fatalf("accepted %q: %d", args, code)
		}
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, raw) {
		t.Fatal("failed registration edited config")
	}
}

func TestAutomaticModules(t *testing.T) {
	t.Parallel()
	home, provider := moduleFixture(t, exportOps)
	mustRun(t, "--root", home, "modules", "sync")
	args := []string{"--root", home, "search", "zamboni", "--limit", "1"}
	local := mustRun(t, args...)
	if strings.Contains(local, "pool:") {
		t.Fatal(local)
	}
	testutil.WriteFile(t, home, ".strata/config.toml", "[search]\nmodule_limit=2\ndense='off'\n[[modules]]\nname='missing'\npath='../missing'\n[[modules]]\nname='pool'\npath='"+provider+"'\n")
	out, warn, code := run(t, args...)
	if code != 0 || !strings.Contains(warn, "skipping module missing") || !strings.Contains(out, "pool:") || !strings.Contains(out, "Home version") || strings.Count(out, "pool:") != 1 {
		t.Fatal(out, warn, code)
	}
	if got := mustRun(t, "--root", home, "search", "zambonii"); strings.Contains(got, "pool:") {
		t.Fatal(got)
	}
	if got := mustRun(t, "--root", home, "search", "where is the server version"); strings.Contains(got, "pool:") {
		t.Fatal(got)
	}
	if got := mustRun(t, "--root", home, "search", "how do I restore the zamboni"); !strings.Contains(got, "pool:restore-zamboni") {
		t.Fatal(got)
	}
	if got := mustRun(t, append(args, "--module", "local")...); strings.Contains(got, "pool:") {
		t.Fatal(got)
	}
	if got := mustRun(t, append(args, "--module", "pool")...); strings.Contains(got, "Home version") {
		t.Fatal(got)
	}
	if got := mustRun(t, append(args, "--kind", "script")...); strings.Contains(got, "pool:") {
		t.Fatal(got)
	}
	if got := mustRun(t, "--root", home, "modules", "list", "--format", "json"); !strings.Contains(got, provider) {
		t.Fatal(got)
	}
}

// autoFixture is a consumer that searches its synced module "pool" and the
// never synced module "away" with every plain search.
func autoFixture(t *testing.T) string {
	t.Helper()
	home, provider := moduleFixture(t, exportOps)
	mustRun(t, "--root", home, "modules", "sync")
	testutil.WriteFile(t, home, ".strata/config.toml", "[search]\nmodule_limit = 1\ndense = \"off\"\n[[modules]]\nname = \"away\"\npath = \"../away\"\n[[modules]]\nname = \"pool\"\npath = \""+provider+"\"\n")
	return home
}

// An automatic listing says what each store found: this instance without a
// hit is a search of this instance all the same, and --limit is suggested only
// for hits it can bring.
func TestAutomaticModulesAccounting(t *testing.T) {
	t.Parallel()
	home := autoFixture(t)
	type listing struct {
		Total  int
		Groups []struct {
			Name        string
			Hits, Total int
		}
	}
	for name, tc := range map[string]struct {
		query, head string
		total       int
		local       int
	}{
		"both stores":  {query: "zamboni", head: "── this repository · 1 of 1\n", total: 2, local: 1},
		"module alone": {query: "restore ledger", head: "── this repository · 0 of 0\n", total: 1},
	} {
		if out := mustRun(t, "--root", home, "search", tc.query); !strings.Contains(out, tc.head) || !strings.Contains(out, "pool:") || strings.Contains(out, "use --limit") {
			t.Errorf("%s: %s", name, out)
		}
		var got listing
		if err := json.Unmarshal([]byte(mustRun(t, "--root", home, "search", tc.query, "--format", "json")), &got); err != nil {
			t.Fatal(err)
		}
		if got.Total != tc.total || len(got.Groups) != 2 || got.Groups[0].Name != "local" || got.Groups[0].Hits != tc.local || got.Groups[1].Name != "pool" {
			t.Errorf("%s: %+v", name, got)
		}
	}
	var events strings.Builder
	for p, body := range tree(t, filepath.Join(home, ".strata", "telemetry")) {
		if strings.HasSuffix(p, ".jsonl") {
			events.WriteString(body)
		}
	}
	if n := strings.Count(events.String(), `"modules":["local","pool"]`); n != 4 {
		t.Errorf("%d of 4 searches recorded as searches of this instance too:\n%s", n, events.String())
	}
}

// A module without a copy costs its own hits only, and both the search and the
// session banner say how to get it.
func TestAutomaticModulesNotSynced(t *testing.T) {
	t.Parallel()
	home := autoFixture(t)
	const remedy = "strata modules sync away"
	// A healthy miss in pool must not count as a skipped store.
	args := []string{"--root", home, "search", "quartz", "--kind", "shard", "--format", "json", "-q"}
	data := mustRun(t, args...)
	var got struct{ Skipped []map[string]string }
	if err := json.Unmarshal([]byte(data), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Skipped) != 1 || len(got.Skipped[0]) != 2 || got.Skipped[0]["module"] != "away" || got.Skipped[0]["reason"] != "not_synced" {
		t.Errorf("coverage: %s", data)
	}
	if local := mustRun(t, append(args, "--module", "local")...); strings.Contains(local, `"skipped"`) {
		t.Error(local)
	}
	if out, warn, code := run(t, "--root", home, "search", "zamboni"); code != 0 || !strings.Contains(out, "pool:") || !strings.Contains(warn, remedy) {
		t.Errorf("search: code=%d %s\n%s", code, warn, out)
	}
	var out, errb bytes.Buffer
	in := strings.NewReader(`{"session_id":"s1","cwd":"` + home + `"}`)
	if code := Main([]string{"--root", home, "hook", "session-start"}, Streams{In: in, Out: &out, Err: &errb}); code != 0 {
		t.Fatalf("session-start: %d %s", code, errb.String())
	}
	if banner := out.String(); !strings.Contains(banner, "Search includes pool.") || !strings.Contains(banner, "Not synced: away") {
		t.Error(banner)
	}
}

// A build that lacks a [search] setting says so on a search: the listing is
// not the one the config asks for.
func TestSearchNamesUnknownSetting(t *testing.T) {
	t.Parallel()
	home, _ := moduleFixture(t, exportOps)
	testutil.WriteFile(t, home, ".strata/config.toml", "[search]\ndense = \"off\"\nfuture_limit = 2\n[garden]\nfuture = 1\n")
	out, warn, code := run(t, "--root", home, "search", "zamboni", "--format", "json")
	if code != 0 || !json.Valid([]byte(out)) || strings.Count(warn, "search.future_limit") != 1 || strings.Contains(warn, "garden.future") {
		t.Errorf("code=%d %s\n%s", code, warn, out)
	}
	if _, warn, _ := run(t, "--root", home, "--verbose", "search", "zamboni"); strings.Contains(warn, "this build ignores") {
		t.Errorf("said twice with --verbose: %s", warn)
	}
	if _, warn, _ := run(t, "--root", home, "show", "shared-id"); strings.Contains(warn, "future") {
		t.Errorf("show: %s", warn)
	}
}

func TestLiveModule(t *testing.T) {
	t.Parallel()
	home, app := t.TempDir(), t.TempDir()
	testutil.WriteFile(t, home, ".strata/config.toml", "[search]\nmodule_limit=2\ndense='off'\n")
	testutil.WriteFile(t, app, ".strata/config.toml", exportOps)
	call := func(args ...string) string { return mustRun(t, append([]string{"--root", home}, args...)...) }
	call("modules", "register", "pool", app, "--live")
	if got := call("modules", "status"); !strings.Contains(got, "live") {
		t.Fatal(got)
	}
	const p = "knowledge/ops/rink.md"
	testutil.WriteFile(t, app, "knowledge/people/hidden.md", note("hidden", "Zamboni hidden", ""))
	testutil.WriteFile(t, app, "knowledge/ops/restricted.md", strings.Replace(note("restricted", "Zamboni restricted", ""), "tags:", "sensitive: true\ntags:", 1))
	for _, id := range []string{"hidden", "restricted"} {
		if _, _, code := run(t, "--root", home, "show", "pool:"+id); code == 0 {
			t.Fatal(id)
		}
	}
	testutil.WriteFile(t, app, p, note("rink", "Zamboni schedule", ""))
	if got := call("search", "zamboni"); !strings.Contains(got, "pool:rink") {
		t.Fatal(got)
	}
	testutil.WriteFile(t, app, p, note("rink", "Overtime rules", ""))
	if got := call("show", "pool:rink"); !strings.Contains(got, "Overtime rules") {
		t.Fatal(got)
	}
	if got := call("search", "overtime", "--module", "pool"); !strings.Contains(got, "pool:rink") {
		t.Fatal(got)
	}
	if err := os.Remove(filepath.Join(app, p)); err != nil {
		t.Fatal(err)
	}
	if got := call("search", "overtime"); strings.Contains(got, "pool:rink") {
		t.Fatal(got)
	}
	if _, _, code := run(t, "--root", home, "show", "pool:rink"); code == 0 {
		t.Fatal("deleted shard still visible")
	}
	for _, file := range []string{"cache/modules/pool", "modules.lock"} {
		if _, err := os.Stat(filepath.Join(home, ".strata", file)); !os.IsNotExist(err) {
			t.Fatal(file, err)
		}
	}
}

func TestModuleCaptureRelated(t *testing.T) {
	t.Parallel()
	home, red := t.TempDir(), t.TempDir()
	for dir, body := range map[string]string{home: "Home procedure", red: "Red procedure"} {
		testutil.WriteFile(t, dir, ".strata/config.toml", "[search]\ndense='off'\n")
		testutil.WriteFile(t, dir, "knowledge/ops/test/quartz.md", note("quartz", "Quartz protocol", body))
	}
	call := func(args ...string) string { return mustRun(t, append([]string{"--root", home}, args...)...) }
	call("modules", "register", "red", red, "--direct")
	for _, module := range []bool{false, true} {
		args := []string{"capture", "quartz protocol"}
		id, body, showID := "quartz", "Home procedure", ""
		if module {
			args = append(args, "--module", "red")
			id, body, showID = "red:quartz", "Red procedure", "red:quartz"
		}
		out := call(args...)
		_, rest, ok := strings.Cut(out, "related: ")
		displayed, _, _ := strings.Cut(rest, " ")
		if !ok || displayed != id || !strings.Contains(call("show", displayed), body) {
			t.Errorf("capture: %s", out)
		}
		out = call(append(args, "--format", "json")...)
		var res struct {
			Related []struct {
				ID     string
				ShowID string `json:"show_id"`
			}
		}
		if json.Unmarshal([]byte(out), &res) != nil || len(res.Related) != 1 || res.Related[0].ID != "quartz" || res.Related[0].ShowID != showID {
			t.Errorf("json: %s", out)
		}
	}
}

func TestModuleCaptureDuplicate(t *testing.T) {
	t.Setenv(NowEnv, "2026-11-07T12:00:00Z")
	withModel(t, func() (denseModel, error) { return &fixedModel{vec: angleVec(0)}, nil })
	home := t.TempDir()
	testutil.WriteFile(t, home, ".strata/config.toml", "")
	mustRun(t, "--root", home, "modules", "register", "red", vectorInstance(t, ""), "--direct")
	out := mustRun(t, "--root", home, "capture", paraphrase, "--module", "red")
	if !strings.Contains(out, "related: red:api-error-format  (likely duplicate,") {
		t.Fatal(out)
	}
}

func TestDirectModule(t *testing.T) {
	t.Parallel()
	home, app := t.TempDir(), t.TempDir()
	for _, dir := range []string{home, app} {
		testutil.WriteFile(t, dir, ".strata/config.toml", "[search]\nmodule_limit=2\ndense='off'\n")
	}
	call := func(args ...string) string { return mustRun(t, append([]string{"--root", home}, args...)...) }
	if _, _, code := run(t, "--root", home, "modules", "register", "pool", app, "--direct", "--include", "knowledge/ops/**"); code == 0 {
		t.Fatal("silent widening of path filters")
	}
	call("modules", "register", "pool", app, "--direct")
	if got := call("modules", "status"); !strings.Contains(got, "live (direct)") {
		t.Fatal(got)
	}
	const p = "knowledge/ops/rink.md"
	testutil.WriteFile(t, app, p, note("rink", "Zamboni schedule", ""))
	testutil.WriteFile(t, app, "knowledge/_private/secret.md", note("secret", "Zamboni private", ""))
	if got := call("search", "zamboni"); !strings.Contains(got, "pool:rink") || strings.Contains(got, "pool:secret") {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(app, ".strata", "index.db")); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, app, p, note("rink", "Overtime changes", ""))
	if got := call("show", "pool:rink"); !strings.Contains(got, "Overtime changes") {
		t.Fatal(got)
	}
	if err := os.Remove(filepath.Join(app, p)); err != nil {
		t.Fatal(err)
	}
	if got := call("search", "overtime", "--module", "pool"); strings.Contains(got, "pool:rink") {
		t.Fatal(got)
	}
}

func TestModuleDestinationLint(t *testing.T) {
	t.Parallel()
	home, red := t.TempDir(), t.TempDir()
	for _, dir := range []string{home, red} {
		testutil.WriteFile(t, dir, ".strata/config.toml", "[search]\ndense='off'\n")
		shard := strings.Replace(note("quartz", "Quartz procedure", "\nTODO: finish"), "tags: []", "tags: [ops]\naliases: [old-quartz]", 1)
		testutil.WriteFile(t, dir, "knowledge/ops/test/quartz.md", shard)
		testutil.WriteFile(t, dir, "knowledge/ops/test/link.md", note("link", "Procedure link", "[[old-quartz]]"))
	}
	mustRun(t, "--root", home, "modules", "register", "red", red, "--direct")
	for _, dir := range []string{home, red} {
		args := []string{"--root", home}
		suffix := ""
		if dir == red {
			args = append(args, "--module", "red")
			suffix = " --module red"
		}
		item, _, _ := strings.Cut(mustRun(t, append(args, "capture", "another quartz")...), "\n")
		if _, err := os.Stat(filepath.Join(dir, item)); err != nil {
			t.Fatal(err)
		}
		mustRun(t, append(args, "hubs")...)
		testutil.WriteFile(t, dir, "knowledge/_hubs/hub-ops.md", "stale")
		file := "strata file " + item + suffix + " --into <id>"
		out, stderr, code := run(t, append(args, "lint")...)
		if !strings.Contains(out+stderr, "strata hubs"+suffix+" &&") {
			t.Error(out, stderr)
		}
		if code != fail.Blocking || !strings.Contains(out+stderr, file) || !strings.Contains(stderr, "`strata lint --fix"+suffix+"`") {
			t.Errorf("lint %s: %d %s %s", suffix, code, out, stderr)
		}
		out, _, code = run(t, append(args, "lint", "--format", "json")...)
		var report struct {
			Findings []struct {
				Rule, Severity string
				Hint           string `json:"fix_hint"`
			}
		}
		if code != fail.Blocking || json.NewDecoder(strings.NewReader(out)).Decode(&report) != nil {
			t.Fatalf("json %s: %d %s", suffix, code, out)
		}
		want := map[string]string{"inbox/unfiled": "warning", "shard/placeholder": "error", "link/alias": "warning"}
		for _, f := range report.Findings {
			if f.Severity != want[f.Rule] {
				continue
			}
			if f.Rule == "inbox/unfiled" && !strings.Contains(f.Hint, file) || f.Rule == "link/alias" && !strings.Contains(f.Hint, "`strata lint --fix"+suffix+"`") {
				t.Error(f.Hint)
			}
			delete(want, f.Rule)
		}
		if len(want) > 0 {
			t.Errorf("missing findings: %v", want)
		}
	}
}

func TestModuleDestination(t *testing.T) {
	t.Parallel()
	home, app := moduleFixture(t, exportOps)
	call := func(args ...string) string { return mustRun(t, append([]string{"--root", home}, args...)...) }
	call("modules", "register", "rink", app, "--direct")
	call("modules", "register", "offline", "../unavailable", "--direct")
	for _, name := range []string{"", "unknown", "pool", "offline", "all", "local", "rink,pool"} {
		if _, _, code := run(t, "--root", home, "capture", "unroutable", "--module", name); code == 0 {
			t.Fatal(name)
		}
	}
	out := call("capture", "Surface temperature reading", "--module", "rink")
	item, _, _ := strings.Cut(out, "\n")
	if !strings.Contains(out, "strata file "+item+" --module rink") {
		t.Fatal(out)
	}
	if _, err := os.Stat(filepath.Join(app, item)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "knowledge", "_inbox")); !os.IsNotExist(err) {
		t.Fatal("local inbox changed", err)
	}
	call("file", item, "--module", "rink", "--new", "ops/ice/temperature", "--title", "Surface temperature", "--summary", "Record surface temperature.")
	if got := call("show", "rink:temperature"); !strings.Contains(got, "Surface temperature") {
		t.Fatal(got)
	}
}

func directPair(t *testing.T) (home, lost string) {
	t.Helper()
	home, red := t.TempDir(), t.TempDir()
	lost = filepath.Join(home, "lost")
	for _, dir := range []string{home, red} {
		testutil.WriteFile(t, dir, ".strata/config.toml", "[search]\nmodule_limit=2\ndense='off'\n")
	}
	testutil.WriteFile(t, red, "knowledge/ops/quartz.md", note("quartz", "Quartz protocol", "Check the clock."))
	mustRun(t, "--root", home, "modules", "register", "red", red, "--direct")
	mustRun(t, "--root", home, "modules", "register", "lost", lost, "--direct")
	return home, lost
}

func TestModuleFailuresStayApartJSON(t *testing.T) {
	t.Parallel()
	home, _ := directPair(t)
	for _, id := range []string{"lost:quartz", "red:missing"} {
		out, stderr, code := run(t, "--root", home, "show", "red:quartz", id, "--format", "json")
		var got struct {
			V             int
			Docs, Missing []struct{ ID string }
			Error         struct{ Code int }
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Errorf("%s: %v", id, err)
			continue
		}
		if code == 0 || stderr == "" || got.V != 1 || got.Error.Code != code || len(got.Docs) != 1 || got.Docs[0].ID != "red:quartz" || len(got.Missing) != 1 || got.Missing[0].ID != id {
			t.Errorf("%s: code=%d %+v %s", id, code, got, stderr)
		}
	}
}

func TestFailedStoreHints(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	testutil.WriteFile(t, home, ".strata/config.toml", `[search]
dense = "off"
[[modules]]
name = "east"
path = "../east"
[[modules]]
name = "west"
path = "../west"
`)
	for _, args := range [][]string{
		{"search", "quartz", "--module", "local,east,west"},
		{"search", "quartz", "--module", "east,west"},
		{"show", "east:quartz", "west:quartz"},
	} {
		_, stderr, code := run(t, append([]string{"--root", home}, args...)...)
		if code == 0 || !strings.Contains(stderr, "strata modules sync east") || !strings.Contains(stderr, "strata modules sync west") {
			t.Errorf("%v: %d %s", args, code, stderr)
		}
	}
}

func TestExplicitPartialSearch(t *testing.T) {
	t.Parallel()
	home, _ := directPair(t)
	for _, selector := range []string{"red,lost", "lost,red", "all"} {
		out, stderr, code := run(t, "--root", home, "search", "quartz", "--module", selector, "--kind", "shard", "--format", "json")
		var got struct {
			V, Total int
			Results  []struct{ ID string }
			Error    struct {
				Code    int
				Modules []string
			}
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		if code != fail.Partial || !strings.Contains(stderr, "lost") || got.V != 1 || got.Error.Code != code || strings.Join(got.Error.Modules, ",") != "lost" || got.Total != 1 || len(got.Results) != 1 || got.Results[0].ID != "red:quartz" {
			t.Errorf("%s: code=%d %+v %s", selector, code, got, stderr)
		}
	}
	for _, selector := range []string{"red,unknown", "lost"} {
		if out, _, code := run(t, "--root", home, "search", "quartz", "--module", selector); code == 0 || out != "" {
			t.Errorf("%s: %d %s", selector, code, out)
		}
	}
}

func TestMissingProviderAdvice(t *testing.T) {
	t.Parallel()
	home, lost := directPair(t)
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"search", "quartz", "--module", "lost"}, fail.NotInstance},
		{[]string{"show", "lost:quartz"}, fail.NotInstance},
		{[]string{"search", "quartz"}, fail.OK},
		{[]string{"capture", "--module", "lost", "Quartz clock procedure"}, fail.NotInstance},
	} {
		_, stderr, code := run(t, append([]string{"--root", home}, tc.args...)...)
		if code != tc.code || !strings.Contains(stderr, "lost") || !strings.Contains(stderr, "strata modules status") || strings.Contains(stderr, "strata init") {
			t.Errorf("%v: %d %s", tc.args, code, stderr)
		}
	}
	if _, err := os.Stat(lost); !os.IsNotExist(err) {
		t.Fatalf("expected absent provider, got %v", err)
	}
	testutil.WriteFile(t, lost, ".strata/config.toml", "[broken")
	if _, stderr, code := run(t, "--root", home, "search", "quartz", "--module", "lost"); code != fail.NotInstance || !strings.Contains(stderr, "fix .strata/config.toml") || strings.Contains(stderr, "strata modules status") {
		t.Errorf("malformed config: %d %s", code, stderr)
	}
}

func TestModuleSkippedRefresh(t *testing.T) {
	t.Parallel()
	home, blue := t.TempDir(), t.TempDir()
	for _, dir := range []string{home, blue} {
		testutil.WriteFile(t, dir, ".strata/config.toml", "[search]\nmodule_limit=2\ndense='off'\n")
	}
	mustRun(t, "--root", home, "modules", "register", "blue", blue, "--direct")
	testutil.WriteFile(t, blue, "knowledge/ops/old.md", note("old", "Existing procedure", ""))
	mustRun(t, "--root", home, "show", "blue:old")
	lock, err := fsutil.TryLock(filepath.Join(blue, index.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, blue, "knowledge/ops/crimson.md", strings.Replace(note("crimson", "Crimson procedure", ""), "tags: []", "tags: [crimsontag]", 1))
	check := func(warn bool, args ...string) string {
		t.Helper()
		out, stderr, code := run(t, append([]string{"--root", home}, args...)...)
		if code != 0 || strings.Contains(stderr, "--strict-fresh") != warn || (warn && !strings.Contains(stderr, "blue")) {
			t.Errorf("%v: code %d stderr %q", args, code, stderr)
		}
		return out
	}
	query := []string{"search", "crimson", "--tag", "crimsontag", "--format", "json"}
	explicit := append(slices.Clone(query), "--module", "blue")
	check(true, explicit...)
	check(true, query...)
	check(true, "show", "blue:old")
	check(false, append(explicit, "--no-refresh")...)
	if err := lock.Unlock(); err != nil {
		t.Fatal(err)
	}
	if out := check(false, explicit...); !strings.Contains(out, "blue:crimson") {
		t.Fatal(out)
	}
}

func quartzStores(t *testing.T, body string) (home, red string) {
	t.Helper()
	home, red = t.TempDir(), t.TempDir()
	const cfg = "[search]\nmodule_limit=2\ndense='off'\n"
	testutil.WriteFile(t, home, ".strata/config.toml", cfg)
	for name, dir := range map[string]string{"red": red, "blue": t.TempDir()} {
		testutil.WriteFile(t, dir, ".strata/config.toml", cfg)
		testutil.WriteFile(t, dir, "knowledge/ops/quartz.md", note("quartz", "Quartz protocol", body))
		testutil.WriteFile(t, dir, "knowledge/ops/hub-ops.md", note("hub-ops", "Operations guide", ""))
		mustRun(t, "--root", home, "modules", "register", name, dir, "--direct")
	}
	return home, red
}

func TestModuleShowBudget(t *testing.T) {
	t.Parallel()
	const line = "abcdefghij\n"
	home, _ := quartzStores(t, "[[hub-ops]]\n"+strings.Repeat(line, 200))
	for _, ids := range [][2]string{{"red:quartz", "blue:quartz"}, {"blue:quartz", "red:quartz"}} {
		show := func(budget string) []search.ShownDoc {
			raw := mustRun(t, "--root", home, "show", ids[0], ids[1], "--links", "1", "--budget", budget, "--format", "json")
			var res search.ShowResult
			if err := json.Unmarshal([]byte(raw), &res); err != nil {
				t.Fatal(err)
			}
			return res.Docs
		}
		want := search.ShowResult{Docs: show("0")}
		if docs := want.Docs; len(docs) != 4 || !docs[2].Linked || !docs[3].Linked {
			t.Fatal("expected two linked notes")
		}
		const budget = 300
		want.ApplyBudget(budget)
		docs := show(strconv.Itoa(budget))
		if len(docs) != 2 {
			t.Fatal("links should yield first")
		}
		a, b := len(docs[0].Content), len(docs[1].Content)
		if a-b > len(line) || b-a > len(line) {
			t.Errorf("%v: unequal shares %d/%d", ids, a, b)
		}
		if len(want.Docs) != len(docs) {
			t.Fatal("unexpected budgeted document count")
		}
		for i, d := range docs {
			if d.Content != want.Docs[i].Content {
				t.Errorf("%s: content differs from shared budget", d.ID)
			}
			if d.ID != ids[i] || !strings.Contains(d.Truncated, "show "+ids[i]) {
				t.Errorf("unexpected %s %s", d.ID, d.Truncated)
			}
		}
	}
}

func TestSingleModuleSuggestions(t *testing.T) {
	t.Parallel()
	home, red := quartzStores(t, "")
	for _, format := range []string{"line", "json"} {
		hints := func(dir string, args ...string) string {
			raw := mustRun(t, append([]string{"--root", dir, "search", "quartz tag:foo", "--format", format}, args...)...)
			if format == "json" {
				var result search.Result
				if err := json.Unmarshal([]byte(raw), &result); err != nil {
					t.Fatal(err)
				}
				return strings.Join(result.Suggestions, "\n")
			}
			return raw
		}
		local, explicit := hints(red), hints(home, "--module", "red")
		const drop = "try removing filter tag:foo (1 results)"
		if !strings.Contains(local, drop) || !strings.Contains(explicit, drop) || !strings.Contains(explicit, "did you mean red:quartz?") || strings.Contains(explicit, "did you mean quartz?") {
			t.Errorf("%s local=%q explicit=%q", format, local, explicit)
		}
		if auto := hints(home); strings.Contains(auto, "quartz?") || strings.Contains(auto, drop) {
			t.Errorf("preview leaked: %s", auto)
		}
	}
}

func TestBriefModuleAdvisories(t *testing.T) {
	t.Parallel()
	home, _ := quartzStores(t, "")
	show := func(args ...string) string {
		return mustRun(t, append([]string{"--root", home, "show"}, args...)...)
	}
	ids := []string{"red:quartz", "blue:quartz", "red:hub-ops"}
	full := show(ids...)
	brief := show(append(ids, "--brief")...)
	rest := brief
	for _, id := range ids {
		var found bool
		_, rest, found = strings.Cut(rest, "═══ "+id+" · ")
		if !found {
			t.Fatalf("missing or unordered header %s: %s", id, brief)
		}
	}
	for _, name := range []string{"red", "blue"} {
		advisory := "ⓘ from module " + name + " (live): it informs here; its decisions and standards bind only work in that repository\n"
		if strings.Count(brief, advisory) != 1 || strings.Count(full, advisory) != strings.Count(strings.Join(ids, " "), name+":") {
			t.Errorf("unexpected %s provenance in %q", name, brief)
		}
	}
	t.Logf("brief bytes: %d", len(brief))
}
