package garden

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// value is a number with the unit that follows it, if any.
type value struct{ num, unit string }

// unit is a unit of measure: its dimension and its size in the dimension's
// base unit (seconds, bytes).
type unit struct {
	class string
	size  float64
}

// units are the known units of measure. A month is 30 days and a year 365;
// sameAmount allows for the rounding.
var units = func() map[string]unit {
	m := map[string]unit{}
	for class, sizes := range map[string]map[string]float64{
		"time": {
			"ms msec millisecond": 0.001, "s sec second": 1, "m min minute": 60, "h hr hour": 3600,
			"d day": 86400, "week": 7 * 86400, "month": 30 * 86400, "yr year": 365 * 86400,
		},
		"size": {
			"b byte": 1, "kb kib kilobyte": 1 << 10, "mb mib megabyte": 1 << 20,
			"gb gib gigabyte": 1 << 30, "tb tib terabyte": 1 << 40,
		},
		"percent": {"% percent pct": 1},
	} {
		for names, size := range sizes {
			for _, n := range strings.Fields(names) {
				m[n] = unit{class, size}
				m[n+"s"] = m[n] // "secs" is too short for stem
			}
		}
	}
	return m
}()

// sameAmount reports whether two values state one amount: the same text, or
// amounts of one dimension that are equal in its base unit (90 minutes and 1.5
// hours). Between different units 5% is allowed, which covers 1000 against
// 1024 (2 GB, 2000 MB) and calendar rounding (12 months, 1 year).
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
	a, b = a*u.size, b*v.size
	slack := 1e-9
	if u.size != v.size {
		slack = 0.05
	}
	return math.Abs(a-b) <= slack*max(math.Abs(a), math.Abs(b))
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

// unitValuesDiffer is valuesDiffer over the values that state a unit.
func unitValuesDiffer(a, b []value) bool {
	bare := func(v value) bool { return v.unit == "" }
	return valuesDiffer(slices.DeleteFunc(slices.Clone(a), bare), slices.DeleteFunc(slices.Clone(b), bare))
}

// sameUnit: known units of one dimension, the same counted noun (3 nodes, 5
// nodes) or two bare numbers (port 9100, port 9113).
func sameUnit(u, v string) bool {
	return u == v || units[u].class != "" && units[u].class == units[v].class
}

// thousands is a number with separators, which is one value and not two.
var thousands = regexp.MustCompile(`\b\d{1,3}(?:,\d{3})+\b`)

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

// quantityAt reports whether toks[i] is a number with a unit. A clock time
// ("after 5 pm", "after 02:00 UTC") is a moment, not a quantity.
func quantityAt(toks []string, i int) bool {
	if i >= len(toks) || !hasDigit(toks[i]) {
		return false
	}
	var s statement
	s.addValue(toks, i)
	if _, err := strconv.ParseFloat(s.vals[0].num, 64); err != nil {
		return false
	}
	return s.vals[0].unit != "" && !clockWords[s.vals[0].unit]
}

var (
	// notUnits are words that follow a number without being its unit ("22
	// since the upgrade").
	notUnits   = wordSet("since until when while where during through via before after because unless under over")
	clockWords = wordSet("am pm utc gmt")
)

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

// qualifiers are sets of stemmed words that name counterparts of one another.
var qualifiers = []map[string]bool{
	wordSet("connect read write idle"),
	wordSet("production prod staging development dev"),
	wordSet("primary replica"),
	wordSet("upload download"),
	wordSet("hot warm cold"),
	wordSet("min minimum max maximum"),
	wordSet("access refresh"),
	wordSet("add remove"),
	wordSet("start startup stop shutdown shut"),
	wordSet("soft hard"),
	wordSet("hourly nightly daily weekly monthly yearly"),
}

func wordSet(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}
