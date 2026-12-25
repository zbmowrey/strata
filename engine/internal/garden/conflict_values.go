package garden

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// value is a number with the unit that follows it, if any.
type value struct{ num, unit string }

// unit is a unit of measure: its dimension and its size in the dimension's
// base unit (seconds, bytes).
type unit struct {
	class    string
	size     float64
	decimal  float64 // a byte size counted in thousands, not in 1024s
	calendar bool    // a month or a year, whose length in days varies
}

const (
	classTime = "time"
	classSize = "size"
	daySecs   = 86400
	yearSecs  = 365 * daySecs
)

// units are the known units of measure. No name may be written twice, or the
// map's random order would pick its meaning: the plural of a one-letter name is
// left out because "ms" is not minutes.
var units = func() map[string]unit {
	m := map[string]unit{}
	for names, u := range map[string]unit{
		"ms msec millisecond": {class: classTime, size: 0.001},
		"s sec second":        {class: classTime, size: 1},
		"m min minute":        {class: classTime, size: 60},
		"h hr hour":           {class: classTime, size: 3600},
		"d day":               {class: classTime, size: daySecs},
		"week":                {class: classTime, size: 7 * daySecs},
		"month":               {class: classTime, size: yearSecs / 12.0, calendar: true},
		"yr year":             {class: classTime, size: yearSecs, calendar: true},
		"b byte":              {class: classSize, size: 1, decimal: 1},
		"kb kib kilobyte":     {class: classSize, size: 1 << 10, decimal: 1e3},
		"mb mib megabyte":     {class: classSize, size: 1 << 20, decimal: 1e6},
		"gb gib gigabyte":     {class: classSize, size: 1 << 30, decimal: 1e9},
		"tb tib terabyte":     {class: classSize, size: 1 << 40, decimal: 1e12},
		"% percent pct":       {class: "percent", size: 1},
	} {
		for _, n := range strings.Fields(names) {
			m[n] = u
			if len(n) > 1 {
				m[n+"s"] = u // "secs" is too short for stem
			}
		}
	}
	return m
}()

// sameAmount reports whether two values state one amount: the same text, or
// amounts of one dimension that are equal in its base unit (90 minutes and 1.5
// hours). Sizes may be counted in 1024s or in thousands (2 GB is 2048 MB and
// 2000 MB). A month or a year against a fixed unit may be 5% off, since its
// length varies (30 days, 1 month).
func sameAmount(x, y value) bool {
	if x == y {
		return true
	}
	u, v := units[x.unit], units[y.unit]
	if u.class == "" || u.class != v.class {
		return false
	}
	a, errA := strconv.ParseFloat(x.num, 64)
	b, errB := strconv.ParseFloat(y.num, 64)
	if errA != nil || errB != nil {
		return false
	}
	slack := 1e-9
	if u.calendar != v.calendar {
		slack = 0.05
	}
	near := func(p, q float64) bool { return math.Abs(p-q) <= slack*max(math.Abs(p), math.Abs(q)) }
	return near(a*u.size, b*v.size) || u.class == classSize && near(a*u.decimal, b*v.decimal)
}

// valuesDiffer reports whether each side holds a value the other lacks, in
// one unit (60 seconds against 90 seconds; 30 minutes against 8 hours; see
// sameUnit). A subset (ports 80 and 443 against port 443) agrees, and values in
// different units (120 seconds against 200 MB) are different attributes.
func valuesDiffer(a, b []value) bool {
	for _, x := range a {
		if holds(b, x) {
			continue
		}
		for _, y := range b {
			if !holds(a, y) && sameUnit(x.unit, y.unit) {
				return true
			}
		}
	}
	return false
}

// holds reports whether vals states the amount v.
func holds(vals []value, v value) bool {
	return slices.ContainsFunc(vals, func(w value) bool { return sameAmount(v, w) })
}

// ratio reports whether v compares with a baseline ("0.98 times Markdown's").
// Reworded, two ratios rarely name the same baseline. A whole number of times
// is a count ("retried 3 times").
func (v value) ratio() bool { return v.unit == "time" && strings.Contains(v.num, ".") }

// unitValuesDiffer is valuesDiffer over the values that state a unit, ratios
// left out.
func unitValuesDiffer(a, b []value) bool {
	bare := func(v value) bool { return v.unit == "" || v.ratio() }
	return valuesDiffer(slices.DeleteFunc(slices.Clone(a), bare), slices.DeleteFunc(slices.Clone(b), bare))
}

// sameUnit: known units of one dimension, the same counted noun (3 nodes, 5
// nodes) or two bare numbers (port 9100, port 9113).
func sameUnit(u, v string) bool {
	return u == v || units[u].class != "" && units[u].class == units[v].class
}

// thousands is a number with separators, with the word before it when that
// names things listed by number.
var thousands = regexp.MustCompile(`(?:\b(?:ports?|vlans?|codes?|status|statuses)[\s:]+)?\b\d{1,3}(?:,\d{3})+\b`)

// joinThousands reads 10,000 as one number. After a word such as ports,
// "80,443" is a list and stays two values.
func joinThousands(text string) string {
	return thousands.ReplaceAllStringFunc(text, func(n string) string {
		if !unicode.IsDigit(rune(n[0])) {
			return n
		}
		return strings.ReplaceAll(n, ",", "")
	})
}

// attached is a number written together with its unit: 30s, 80%, 7-day.
var attached = regexp.MustCompile(`^(\d+(?:\.\d+)?)-?([a-z]+|%)$`)

// addValue records the value at toks[i] with its unit, attached to the number
// or the next token when that is a content word, and returns the index of the
// last token used.
func (s *statement) addValue(toks []string, i int) int {
	v := value{num: toks[i]}
	if m := attached.FindStringSubmatch(v.num); len(m) == 3 && units[m[2]].class != "" {
		v = value{num: m[1], unit: stem(m[2])}
	} else if n := i + 1; n < len(toks) && !hasDigit(toks[n]) && !negation(toks[n]) && !conflictStop[toks[n]] && !notUnits[toks[n]] {
		v.unit = stem(toks[n])
		i = n
	}
	if !slices.Contains(s.vals, v) {
		s.vals = append(s.vals, v)
	}
	return i
}

// durationAt reports whether toks[i] is a number with a unit of time, with at
// most one word between them ("90 calendar days"). A clock
// time, a date or a count ("after 5 pm", "after 22 December", "after 3
// failures") is a moment, not a duration.
func durationAt(toks []string, i int) bool {
	if i >= len(toks) || !hasDigit(toks[i]) {
		return false
	}
	var s statement
	s.addValue(toks, i)
	if _, err := strconv.ParseFloat(s.vals[0].num, 64); err != nil {
		return false
	}
	return units[s.vals[0].unit].class == classTime || i+2 < len(toks) && !hasDigit(toks[i+1]) && units[toks[i+2]].class == classTime
}

// notUnits are words that follow a number without being its unit ("22 since
// the upgrade").
var notUnits = wordSet("since until when while where during through via before after because unless under over")

// otherAttribute reports whether two statements with different values are
// about different attributes of one thing, so that both can be true: one names
// a qualifier and the other its counterpart ("connect timeout", "idle
// timeout"), or one value is an interval and the other a run time or a lifetime
// ("rebuilt every 24 hours", "a rebuild takes 40 minutes").
func otherAttribute(s, t statement) bool {
	if a, b := s.role(), t.role(); a != "" && b != "" && a != b {
		return true
	}
	for _, set := range qualifiers {
		if q, r := only(s.words, t.words, set), only(t.words, s.words, set); q && r {
			return true
		}
	}
	return false
}

// only reports whether a holds a word of set that b lacks.
func only(a, b []string, set map[string]bool) bool {
	return slices.ContainsFunc(a, func(w string) bool { return set[w] && !slices.Contains(b, w) })
}

// role names what a statement's value measures, when its words say so: an
// interval, a run time or a lifetime.
func (s statement) role() string {
	if s.every {
		return roleInterval
	}
	for _, w := range s.words {
		if r := roles[w]; r != "" {
			return r
		}
	}
	return ""
}

// roles maps a stemmed word to what it says a value measures.
var roles = func() map[string]string {
	m := map[string]string{}
	for role, words := range map[string]string{
		roleInterval: "interval frequency cadence",
		"run time":   "take took finish finishes complete",
		"lifetime":   "keep kept retain retained retention expire expiry lifetime ttl",
	} {
		for _, w := range strings.Fields(words) {
			m[stem(w)] = role
		}
	}
	return m
}()

const roleInterval = "interval"

// synonyms maps a stemmed word to the one it is compared as, so that two
// spellings of one qualifier are not taken for counterparts.
var synonyms = map[string]string{
	"prod": "production", "dev": "development", "min": "minimum", "max": "maximum",
	"startup": "start", "shutdown": "stop", "shut": "stop", "nightly": "daily",
}

// qualifiers are sets of words, stemmed and with synonyms folded, that name
// counterparts of one another.
var qualifiers = []map[string]bool{
	wordSet("connect read write idle"),
	wordSet("production staging development"),
	wordSet("primary replica"),
	wordSet("upload download"),
	wordSet("hot warm cold"),
	wordSet("minimum maximum"),
	wordSet("access refresh"),
	wordSet("add remove"),
	wordSet("start stop"),
	wordSet("soft hard"),
	wordSet("hourly daily weekly monthly yearly"),
}

func wordSet(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}
