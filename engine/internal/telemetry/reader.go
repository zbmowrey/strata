package telemetry

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
)

// Record is one decoded telemetry line.
type Record struct {
	Time    time.Time
	Fields  map[string]any
	Session string
	Name    string
}

// Str returns a string field ("" when absent or not a string).
func (r Record) Str(key string) string {
	s, _ := r.Fields[key].(string)
	return s
}

// Int returns a numeric field as int (0 when absent).
func (r Record) Int(key string) int {
	f, _ := r.Fields[key].(float64)
	return int(f)
}

// Strs returns a string-list field.
func (r Record) Strs(key string) []string {
	raw, _ := r.Fields[key].([]any)
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// logFile is one telemetry file: a day, a legacy month, or a foreign name
// (zero start: always read, never pruned).
type logFile struct {
	start time.Time // first instant the file can hold
	end   time.Time // first instant after it
	path  string
	daily bool
}

// logFiles lists the event files of an instance, by name.
func logFiles(root string) ([]logFile, error) {
	paths, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(Dir), "*.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: %w", err)
	}
	slices.Sort(paths)
	out := make([]logFile, 0, len(paths))
	for _, p := range paths {
		f := logFile{path: p}
		stem := strings.TrimSuffix(filepath.Base(p), ".jsonl")
		if t, err := time.Parse(dayLayout, stem); err == nil {
			f.start, f.end, f.daily = t, t.AddDate(0, 0, 1), true
		} else if t, err := time.Parse(monthLayout, stem); err == nil {
			f.start, f.end = t, t.AddDate(0, 1, 0)
		}
		out = append(out, f)
	}
	return out, nil
}

// Read returns the events at or after since (zero = all), oldest first,
// optionally limited to the given event names, from daily and monthly files
// alike. Malformed lines are skipped.
func Read(inst *config.Instance, since time.Time, names ...string) ([]Record, error) {
	files, err := logFiles(inst.Root)
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, f := range files {
		if !f.start.IsZero() && !since.IsZero() && !f.end.After(since) {
			continue
		}
		recs, err := readFile(f.path, since, names)
		if err != nil {
			return nil, err
		}
		out = append(out, recs...)
	}
	// A month can be split between a monthly file and daily files (the month
	// the engine was upgraded in), and names do not sort by time across them.
	slices.SortStableFunc(out, func(a, b Record) int { return a.Time.Compare(b.Time) })
	return out, nil
}

func readFile(path string, since time.Time, names []string) ([]Record, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: engine-owned telemetry file
	if err != nil {
		return nil, fmt.Errorf("telemetry: %w", err)
	}
	var out []Record
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		r := Record{Fields: m}
		r.Name, _ = m["event"].(string)
		r.Session, _ = m["session"].(string)
		ts, _ := m["ts"].(string)
		r.Time, _ = time.Parse(time.RFC3339Nano, ts)
		if r.Name == "" || r.Time.IsZero() || r.Time.Before(since) || (len(names) > 0 && !slices.Contains(names, r.Name)) {
			continue
		}
		out = append(out, r)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("telemetry %s: %w", path, err)
	}
	return out, nil
}

// lineTime is the timestamp of one raw line (zero when it has none).
func lineTime(line []byte) time.Time {
	var m struct {
		TS string `json:"ts"`
	}
	if json.Unmarshal(line, &m) != nil {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, m.TS)
	return t
}

// lines splits raw file content into its non-empty lines.
func lines(raw []byte) [][]byte {
	var out [][]byte
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) > 0 {
			out = append(out, line)
		}
	}
	return out
}
