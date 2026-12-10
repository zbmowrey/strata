package telemetry

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
)

// dirHashes maps every file under the telemetry directory to its sha256.
func dirHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	base := filepath.Join(root, filepath.FromSlash(Dir))
	err := filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p) //nolint:gosec // G304: test fixture
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(base, p)
		out[filepath.ToSlash(rel)] = fmt.Sprintf("%x", sha256.Sum256(raw))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// dayLines is the fixed history of one day: 3 searches (one zero-result,
// each with a planted query), 2 shows of 3 ids (2 joined) and 1 bash event,
// in 2 sessions.
func dayLines(day time.Time) []string {
	d := day.Format(dayLayout)
	return []string{
		fmt.Sprintf(`{"event":"search","query":"CANARY %s alpha","qid":"aaaaa","session":"s1","top_ids":["doc-a","doc-b"],"ts":"%sT01:00:00Z","v":1,"zero":false}`, d, d),
		fmt.Sprintf(`{"event":"search","filters":["tag:CANARY"],"query":"CANARY %s beta","qid":"bbbbb","session":"s2","top_ids":["doc-b"],"ts":"%sT02:00:00Z","v":1,"zero":false}`, d, d),
		fmt.Sprintf(`{"event":"search","query":"CANARY %s none","qid":"ccccc","session":"s2","top_ids":[],"ts":"%sT03:00:00Z","v":1,"zero":true}`, d, d),
		fmt.Sprintf(`{"event":"show","from":[{"id":"doc-a","qid":"aaaaa","how":"session","rank":1},{"id":"doc-b#part","qid":"bbbbb","how":"session","rank":1}],"ids":["doc-a","doc-b#part"],"session":"s1","ts":"%sT04:00:00Z","v":1}`, d),
		fmt.Sprintf(`{"event":"show","ids":["doc-c"],"session":"s2","ts":"%sT05:00:00Z","v":1}`, d),
		fmt.Sprintf(`{"event":"bash","first_token":"go","session":"s1","ts":"%sT06:00:00Z","v":1}`, d),
	}
}

func writeLines(t *testing.T, root, name string, lines []string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(Dir), name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestRetentionWindow is know roadmap R-52's retention check (T3): on 200
// days of telemetry in daily and legacy monthly files, a prune at the default
// 30 days (owner decision 2026-12-10: these are Strata's own logs, 30 is
// plenty; it was 90 in the first draft and 180 before)
// changes no file wholly inside the window, removes every older raw event,
// keeps each expired day's counts in the monthly aggregate, keeps no query
// text there, and is a no-op when repeated.
func TestRetentionWindow(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cfg := config.Default()
	if cfg.Telemetry.Retention != config.Days(30) {
		t.Fatalf("default retention %v, want 30 days", cfg.Telemetry.Retention)
	}
	inst := &config.Instance{Root: root, Config: cfg}
	now := time.Date(2026, 12, 10, 15, 30, 0, 0, time.UTC)
	cutoff := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	first := now.Truncate(24*time.Hour).AddDate(0, 0, -199)
	// Legacy layout up to 2026-11-19 (monthly files), daily from 2026-11-20:
	// November is split between the two, as in the month of an upgrade.
	upgrade := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	monthly := map[string][]string{}
	days := 0
	for d := first; !d.After(now); d = d.AddDate(0, 0, 1) {
		days++
		if d.Before(upgrade) {
			m := d.Format(monthLayout) + ".jsonl"
			monthly[m] = append(monthly[m], dayLines(d)...)
			continue
		}
		writeLines(t, root, d.Format(dayLayout)+".jsonl", dayLines(d))
	}
	for name, lines := range monthly {
		writeLines(t, root, name, lines)
	}
	// One expired day lives in both layouts; a foreign file is nobody's.
	both := time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC)
	writeLines(t, root, both.Format(dayLayout)+".jsonl", dayLines(both)[:3])
	writeLines(t, root, "notes.jsonl", []string{`{"event":"x","query":"CANARY foreign","ts":"2020-01-01T00:00:00Z"}`})
	if days != 200 {
		t.Fatalf("fixture has %d days", days)
	}

	before := dirHashes(t, root)
	dry, err := Prune(inst, now, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := dirHashes(t, root); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Fatal("dry run changed the directory")
	}
	rep, err := Prune(inst, now, false)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(rep) != fmt.Sprint(dry) {
		t.Fatalf("dry run reported %+v, prune did %+v", dry, rep)
	}
	expired := int(cutoff.Sub(first).Hours() / 24)
	if rep.Cutoff != "2026-11-10" || len(rep.Days) != expired || rep.Events != expired*6+3 {
		t.Fatalf("report %+v, want %d days", rep, expired)
	}
	after := dirHashes(t, root)

	// 1. No file wholly inside the window changed; nothing inside it was deleted.
	for name, sum := range before {
		stem := strings.TrimSuffix(name, ".jsonl")
		day, err := time.Parse(dayLayout, stem)
		inside := (err == nil && !day.Before(cutoff)) || name == "notes.jsonl"
		if inside && after[name] != sum {
			t.Errorf("%s is inside the window and changed", name)
		}
		if err == nil && day.Before(cutoff) && after[name] != "" {
			t.Errorf("%s is past the window and still there", name)
		}
	}
	for _, f := range append(rep.Deleted, rep.Rewritten...) {
		stem := strings.TrimSuffix(filepath.Base(f), ".jsonl")
		if day, err := time.Parse(dayLayout, stem); err == nil && !day.Before(cutoff) {
			t.Errorf("pruned a file inside the window: %s", f)
		}
		if month, err := time.Parse(monthLayout, stem); err == nil && !month.Before(cutoff) {
			t.Errorf("pruned a month that starts inside the window: %s", f)
		}
	}
	// 2. Every raw event older than the window is gone; every newer one is kept.
	left, err := Read(inst, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	keptDays := days - expired
	if len(left) != keptDays*6+1 { // +1: the foreign file's event
		t.Fatalf("%d events left, want %d", len(left), keptDays*6+1)
	}
	for _, r := range left {
		if r.Time.Before(cutoff) && r.Name != "x" {
			t.Fatalf("event older than the window survived: %v", r.Time)
		}
	}
	// November's monthly file kept its unexpired lines byte for byte.
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(Dir), "2026-11.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for d := cutoff; d.Before(upgrade); d = d.AddDate(0, 0, 1) {
		want = append(want, dayLines(d)...)
	}
	if string(raw) != strings.Join(want, "\n")+"\n" {
		t.Fatal("the straddling monthly file did not keep exactly its unexpired lines")
	}
	// 3. Each expired day has its counts in the aggregate.
	rolled, err := Rolled(inst, time.Time{})
	if err != nil || len(rolled) != expired {
		t.Fatalf("rolled %d days (%v), want %d", len(rolled), err, expired)
	}
	for _, d := range rolled {
		n := 1
		if d.Day.Equal(both) {
			n = 2 // its three searches were in the monthly and the daily file
		}
		if d.Day.Before(first) || !d.Day.Before(cutoff) || d.Searches != 3*n || d.Events["search"] != 3*n || d.Events["show"] != 2 || d.Events["bash"] != 1 ||
			d.Total != 3+3*n || d.ZeroResults != n || d.Sessions != 2 || d.Shows != 3 || d.ShowsJoined != 2 ||
			d.Shown["doc-a"] != 1 || d.Shown["doc-b"] != 1 || d.Shown["doc-c"] != 1 || d.Surfaced["doc-b"] != 2*n {
			t.Fatalf("aggregate of %s: %+v", d.Day.Format(dayLayout), d.DayCounts)
		}
	}
	// 4. No query text, filter or session id in any aggregate.
	for name := range after {
		if !strings.HasPrefix(name, "rollup/") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(Dir), filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"CANARY", "alpha", "query", "filters", "\"s1\"", "\"s2\""} {
			if strings.Contains(string(raw), banned) {
				t.Errorf("%s holds %q", name, banned)
			}
		}
	}
	// 5. A second prune changes nothing.
	again, err := Prune(inst, now, false)
	if err != nil || again.Events != 0 || len(again.Deleted)+len(again.Rewritten)+len(again.Days) != 0 {
		t.Fatalf("second prune: %v %+v", err, again)
	}
	if got := dirHashes(t, root); fmt.Sprint(got) != fmt.Sprint(after) {
		t.Fatal("second prune changed the directory")
	}
	// Stats over a year count the rolled days beside the raw ones.
	st := Summarize(left)
	st.AddRolled(rolled)
	if st.RolledDays != expired || st.RolledEvents != expired*6+3 || st.Shows != keptDays*3 || st.ShowsJoined != keptDays*2 || st.MedianRank != 1 {
		t.Fatalf("stats %+v", st)
	}
}

// TestPruneKeepsOpenFlagsAndCountsRuns: with raw events kept 30 days, a
// reader's flag stays in the log for FlagDays (the gardener's review-flag
// window) and a script's runs stay as per-script counts (its idle window is
// 90 days). The flag's reason never reaches an aggregate.
func TestPruneKeepsOpenFlagsAndCountsRuns(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	inst := &config.Instance{Root: root, Config: config.Default()}
	now := time.Date(2026, 12, 10, 15, 30, 0, 0, time.UTC)
	today := now.Truncate(24 * time.Hour)
	flag := func(day time.Time, id string) string {
		return fmt.Sprintf(`{"event":"flag","id":%q,"kind":"stale","session":"s9","ts":"%sT07:00:00Z","v":1,"why":"CANARY reason"}`, id, day.Format(dayLayout))
	}
	ran := func(day time.Time, id string) string {
		return fmt.Sprintf(`{"event":"script_run","exit":0,"id":%q,"session":"s9","ts":"%sT08:00:00Z","v":1}`, id, day.Format(dayLayout))
	}
	ancient, old, flagsOnly, recent := today.AddDate(0, 0, -100), today.AddDate(0, 0, -60), today.AddDate(0, 0, -50), today.AddDate(0, 0, -10)
	name := func(d time.Time) string { return d.Format(dayLayout) + ".jsonl" }
	writeLines(t, root, name(ancient), []string{flag(ancient, "doc-z"), ran(ancient, "script-a")})
	writeLines(t, root, name(old), []string{ran(old, "script-a"), flag(old, "doc-a"), ran(old, "script-a"), ran(old, "script-b"), flag(old, "doc-b")})
	writeLines(t, root, name(flagsOnly), []string{flag(flagsOnly, "doc-c")})
	writeLines(t, root, name(recent), []string{flag(recent, "doc-d"), ran(recent, "script-a")})
	before := dirHashes(t, root)

	dry, err := Prune(inst, now, true)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Prune(inst, now, false)
	if err != nil || fmt.Sprint(rep) != fmt.Sprint(dry) {
		t.Fatalf("prune %v: dry %+v, real %+v", err, dry, rep)
	}
	if rep.Events != 5 || fmt.Sprint(rep.Deleted) != fmt.Sprint([]string{Dir + "/" + name(ancient)}) || fmt.Sprint(rep.Rewritten) != fmt.Sprint([]string{Dir + "/" + name(old)}) ||
		fmt.Sprint(rep.Days) != fmt.Sprint([]string{ancient.Format(dayLayout), old.Format(dayLayout)}) {
		t.Fatalf("report %+v", rep)
	}
	after := dirHashes(t, root)
	if after[name(recent)] != before[name(recent)] || after[name(flagsOnly)] != before[name(flagsOnly)] {
		t.Fatal("a day inside the window, or one holding only open flags, changed")
	}
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(Dir), name(old)))
	if err != nil || string(raw) != flag(old, "doc-a")+"\n"+flag(old, "doc-b")+"\n" {
		t.Fatalf("the expired day keeps exactly its flag lines (%v):\n%s", err, raw)
	}
	left, err := Read(inst, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range left {
		if r.Time.Before(today.AddDate(0, 0, -30)) && (r.Name != "flag" || r.Time.Before(today.AddDate(0, 0, -FlagDays))) {
			t.Fatalf("kept past retention: %s %v", r.Name, r.Time)
		}
	}
	if len(left) != 5 { // doc-a, doc-b, doc-c, and the recent day's two events
		t.Fatalf("%d events left", len(left))
	}
	rolled, err := Rolled(inst, time.Time{})
	if err != nil || len(rolled) != 2 {
		t.Fatalf("rolled %v %+v", err, rolled)
	}
	if d := rolled[1]; !d.Day.Equal(old) || d.Total != 5 || d.Events["flag"] != 2 || d.Events["script_run"] != 3 || d.Ran["script-a"] != 2 || d.Ran["script-b"] != 1 || len(d.Shown)+len(d.Surfaced) != 0 {
		t.Fatalf("aggregate of the 60-day-old day: %+v", d.DayCounts)
	}
	if d := rolled[0]; !d.Day.Equal(ancient) || d.Total != 2 || d.Ran["script-a"] != 1 {
		t.Fatalf("aggregate of the 100-day-old day: %+v", d.DayCounts)
	}
	agg, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(RollupDir), old.Format(monthLayout)+".json"))
	if err != nil || strings.Contains(string(agg), "CANARY") || strings.Contains(string(agg), "doc-a") || strings.Contains(string(agg), "s9") {
		t.Fatalf("a flag's reason, target or session reached the aggregate (%v):\n%s", err, agg)
	}
	again, err := Prune(inst, now, false)
	if err != nil || again.Events != 0 || len(again.Deleted)+len(again.Rewritten)+len(again.Days) != 0 || fmt.Sprint(dirHashes(t, root)) != fmt.Sprint(after) {
		t.Fatalf("second prune: %v %+v", err, again)
	}

	// 45 days on, the two older days' flags are past FlagDays: their lines
	// go, and the day counted before keeps its counts. The day that held
	// only a flag is counted now. The recent day leaves the window and keeps
	// its flag.
	later, err := Prune(inst, now.AddDate(0, 0, 45), false)
	if err != nil || later.Events != 4 || len(later.Deleted) != 2 || fmt.Sprint(later.Rewritten) != fmt.Sprint([]string{Dir + "/" + name(recent)}) ||
		fmt.Sprint(later.Days) != fmt.Sprint([]string{flagsOnly.Format(dayLayout), recent.Format(dayLayout)}) {
		t.Fatalf("later prune: %v %+v", err, later)
	}
	if left, _ := Read(inst, time.Time{}); len(left) != 1 || left[0].Str("id") != "doc-d" {
		t.Fatalf("after 45 more days only the youngest flag is left: %+v", left)
	}
	// 90 days on, that flag goes too, and its day is not counted twice.
	last, err := Prune(inst, now.AddDate(0, 0, 90), false)
	if err != nil || last.Events != 1 || len(last.Deleted) != 1 || len(last.Rewritten)+len(last.Days) != 0 {
		t.Fatalf("last prune: %v %+v", err, last)
	}
	if left, _ := Read(inst, time.Time{}); len(left) != 0 {
		t.Fatalf("%d events left after every window passed", len(left))
	}
	rolled, _ = Rolled(inst, time.Time{})
	if len(rolled) != 4 || rolled[1].Total != 5 || rolled[1].Events["flag"] != 2 || rolled[2].Total != 1 || rolled[2].Events["flag"] != 1 ||
		rolled[3].Total != 2 || rolled[3].Events["flag"] != 1 || rolled[3].Ran["script-a"] != 1 {
		t.Fatalf("aggregates after the flags expired: %+v %+v %+v", rolled[1].DayCounts, rolled[2].DayCounts, rolled[3].DayCounts)
	}
}

func TestSplit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	inst := &config.Instance{Root: root, Config: config.Default()}
	d1, d2 := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)
	month := append(append(dayLines(d1), dayLines(d2)[:2]...), "no timestamp here")
	writeLines(t, root, "2026-11.jsonl", month)
	writeLines(t, root, "2026-11-04.jsonl", dayLines(d2)[2:])
	before := dirHashes(t, root)
	dry, err := Split(inst, true)
	if err != nil || len(dry) != 1 || dry[0].Lines != 9 || dry[0].Undated != 1 || strings.Join(dry[0].Days, ",") != "2026-11-01,2026-11-03,2026-11-04" {
		t.Fatalf("dry: %v %+v", err, dry)
	}
	if fmt.Sprint(dirHashes(t, root)) != fmt.Sprint(before) {
		t.Fatal("dry run wrote")
	}
	all, _ := Read(inst, time.Time{})
	if _, err := Split(inst, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(Dir), "2026-11.jsonl")); !os.IsNotExist(err) {
		t.Fatal("monthly file kept")
	}
	raw, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(Dir), "2026-11-04.jsonl"))
	if string(raw) != strings.Join(dayLines(d2), "\n")+"\n" {
		t.Fatalf("merged day out of order:\n%s", raw)
	}
	got, _ := Read(inst, time.Time{})
	if len(got) != len(all) || len(got) != 12 {
		t.Fatalf("events before %d, after %d", len(all), len(got))
	}
	if again, _ := Split(inst, false); len(again) != 0 {
		t.Fatal("nothing left to split")
	}
}
