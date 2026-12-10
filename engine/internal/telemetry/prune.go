package telemetry

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
)

// PruneReport says what a prune did, or with dry set would do. Paths are
// relative to the instance root.
type PruneReport struct {
	Cutoff    string   `json:"cutoff"`    // first day kept (UTC); "" when retention is off
	Deleted   []string `json:"deleted"`   // files removed whole
	Rewritten []string `json:"rewritten"` // files that lost their expired lines (a monthly file, or a day that keeps open flags)
	Days      []string `json:"days"`      // days rolled into the monthly aggregates
	Events    int      `json:"events"`    // raw events removed
}

// Cutoff is the first instant retention keeps: the start of the UTC day of
// now minus [telemetry] retention. Whole days expire, never part of one, so
// an aggregate day is complete. ok is false when retention is off.
func Cutoff(inst *config.Instance, now time.Time) (cutoff time.Time, ok bool) {
	keep := inst.Config.Telemetry.Retention.D()
	if keep <= 0 {
		return time.Time{}, false
	}
	return now.Add(-keep).UTC().Truncate(24 * time.Hour), true
}

// FlagDays is how long a reader's flag (the "flag" event of `strata flag`)
// stays in the raw log, in days. A flag is a report waiting for the gardener,
// not a usage record, so a retention shorter than this does not drop it:
// Prune keeps the flag lines of an expired day until they are this old.
const FlagDays = 90

// flagHold is the first instant whose flag events Prune keeps past the
// retention cutoff.
func flagHold(now time.Time) time.Time {
	return now.AddDate(0, 0, -FlagDays).UTC().Truncate(24 * time.Hour)
}

// Prune applies the retention window. A daily file whose day ended before
// the cutoff is counted into its month's aggregate (rollup/YYYY-MM.json:
// counts only, never query text) and deleted; a monthly file loses its
// expired lines the same way and is deleted once empty. Files inside the
// window are not touched. Flag events younger than FlagDays stay: an expired
// day that has some is rewritten to hold only them. The aggregates are
// written before anything is removed, and a day's entry replaces the earlier
// one, so a repeat after a crash does not double count. With dry set nothing
// is written.
func Prune(inst *config.Instance, now time.Time, dry bool) (PruneReport, error) {
	rep := PruneReport{Deleted: []string{}, Rewritten: []string{}, Days: []string{}}
	if !dry {
		pruneJoin(inst.Root, now)
	}
	cutoff, ok := Cutoff(inst, now)
	if !ok {
		return rep, nil
	}
	rep.Cutoff = cutoff.Format(dayLayout)
	files, err := logFiles(inst.Root)
	if err != nil {
		return rep, err
	}
	agg := newRoller()
	plans, err := planAll(files, cutoff, flagHold(now), agg)
	if err != nil {
		return rep, err
	}
	months, days, err := agg.merge(inst.Root)
	if err != nil {
		return rep, err
	}
	rep.Days = days
	for _, p := range plans {
		rel := relPath(inst.Root, p.file.path)
		rep.Events += p.removed
		if p.kept == nil {
			rep.Deleted = append(rep.Deleted, rel)
		} else {
			rep.Rewritten = append(rep.Rewritten, rel)
		}
	}
	if dry {
		return rep, nil
	}
	if err := writeRollups(inst.Root, months); err != nil {
		return rep, err
	}
	for _, p := range plans {
		if err := p.apply(); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// planAll plans every file that starts before the cutoff.
func planAll(files []logFile, cutoff, hold time.Time, agg *roller) ([]prunePlan, error) {
	var plans []prunePlan
	for _, f := range files {
		if f.start.IsZero() || !f.start.Before(cutoff) {
			continue
		}
		p, err := planPrune(f, cutoff, hold, agg)
		if err != nil {
			return nil, err
		}
		if p.removed > 0 || p.kept == nil {
			plans = append(plans, p)
		}
	}
	return plans, nil
}

// prunePlan is what happens to one file: kept nil deletes it, otherwise it
// is rewritten with kept.
type prunePlan struct {
	kept    []byte
	file    logFile
	removed int
}

// planPrune counts f's expired lines into agg. A daily file before the
// cutoff expires whole, whatever its lines say; a monthly file expires line
// by line (an undated line goes with the first day of its month). A flag
// event at or after hold is kept in the file; it is counted with its day's
// other lines when they go, and a day with nothing to remove is not counted
// again, so a held flag neither drops out of the counts nor re-rolls its day.
func planPrune(f logFile, cutoff, hold time.Time, agg *roller) (prunePlan, error) {
	p := prunePlan{file: f}
	raw, err := os.ReadFile(f.path) //nolint:gosec // G304: engine-owned telemetry file
	if err != nil {
		return p, fmt.Errorf("telemetry: %w", err)
	}
	type heldLine struct {
		day  time.Time
		line []byte
	}
	var kept bytes.Buffer
	var held []heldLine
	removedOn := map[time.Time]bool{}
	for _, line := range lines(raw) {
		t := lineTime(line)
		if !f.daily && !t.IsZero() && !t.Before(cutoff) {
			kept.Write(line)
			kept.WriteByte('\n')
			continue
		}
		day := f.start
		if !f.daily && !t.IsZero() {
			day = t.UTC().Truncate(24 * time.Hour)
		}
		if !t.IsZero() && !t.Before(hold) && isFlag(line) {
			kept.Write(line)
			kept.WriteByte('\n')
			held = append(held, heldLine{day: day, line: line})
			continue
		}
		agg.add(day, line)
		removedOn[day] = true
		p.removed++
	}
	for _, h := range held {
		if removedOn[h.day] {
			agg.add(h.day, h.line)
		}
	}
	if kept.Len() > 0 {
		p.kept = kept.Bytes()
	}
	return p, nil
}

// isFlag reports a "flag" event line.
func isFlag(line []byte) bool {
	var e struct {
		Event string `json:"event"`
	}
	return json.Unmarshal(line, &e) == nil && e.Event == "flag"
}

func (p prunePlan) apply() error {
	if p.kept == nil {
		if err := os.Remove(p.file.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("telemetry: %w", err)
		}
		return nil
	}
	if err := fsutil.WriteAtomic(p.file.path, p.kept, 0o600); err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	return nil
}

func relPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

// SplitFile is one monthly file and the daily files it becomes.
type SplitFile struct {
	File    string   `json:"file"`
	Days    []string `json:"days"`
	Lines   int      `json:"lines"`
	Undated int      `json:"undated"` // lines without a timestamp, kept in the month's first day
}

// Split rewrites legacy monthly files as daily files (optional: readers take
// both). Lines keep their bytes; a day that already has a file gets the
// month's lines merged in time order. The monthly file is removed after its
// days are written. With dry set nothing is written.
func Split(inst *config.Instance, dry bool) ([]SplitFile, error) {
	files, err := logFiles(inst.Root)
	if err != nil {
		return nil, err
	}
	out := []SplitFile{}
	for _, f := range files {
		if f.daily || f.start.IsZero() {
			continue
		}
		sf, err := splitMonth(inst.Root, f, dry)
		if err != nil {
			return out, err
		}
		out = append(out, sf)
	}
	return out, nil
}

func splitMonth(root string, f logFile, dry bool) (SplitFile, error) {
	sf := SplitFile{File: relPath(root, f.path), Days: []string{}}
	raw, err := os.ReadFile(f.path) //nolint:gosec // G304: engine-owned telemetry file
	if err != nil {
		return sf, fmt.Errorf("telemetry: %w", err)
	}
	byDay := map[string][][]byte{}
	for _, line := range lines(raw) {
		sf.Lines++
		day := f.start.Format(dayLayout)
		if t := lineTime(line); t.IsZero() {
			sf.Undated++
		} else {
			day = t.UTC().Format(dayLayout)
		}
		byDay[day] = append(byDay[day], line)
	}
	for day := range byDay {
		sf.Days = append(sf.Days, day)
	}
	slices.Sort(sf.Days)
	if dry {
		return sf, nil
	}
	for _, day := range sf.Days {
		if err := mergeDay(filepath.Join(filepath.Dir(f.path), day+".jsonl"), byDay[day]); err != nil {
			return sf, err
		}
	}
	if err := os.Remove(f.path); err != nil {
		return sf, fmt.Errorf("telemetry: %w", err)
	}
	return sf, nil
}

// mergeDay writes add into the daily file at path, in time order with the
// lines already there.
func mergeDay(path string, add [][]byte) error {
	old, err := os.ReadFile(path) //nolint:gosec // G304: engine-owned telemetry file
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("telemetry: %w", err)
	}
	all := slices.Concat(add, lines(old))
	slices.SortStableFunc(all, func(a, b []byte) int { return lineTime(a).Compare(lineTime(b)) })
	var b bytes.Buffer
	for _, line := range all {
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := fsutil.WriteAtomic(path, b.Bytes(), 0o600); err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	return nil
}
