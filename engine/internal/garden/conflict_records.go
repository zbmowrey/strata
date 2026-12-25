package garden

import (
	"regexp"
	"slices"
)

// code is a numbered name such as L-096: its prefix and its number.
type code struct{ prefix, num string }

var codeRE = regexp.MustCompile(`\b([A-Z]{1,6})-(\d+)\b`)

// minSeries is how many numbers a prefix must carry across an instance's claims
// to be a series of records (tickets, experiments, decisions). It is set above
// the few members of a family that is a value: AES-128 against AES-256, or
// the SHA variants.
const minSeries = 10

func codesIn(text string) []code {
	found := codeRE.FindAllStringSubmatch(text, -1)
	out := make([]code, 0, len(found))
	for _, m := range found {
		out = append(out, code{prefix: m[1], num: m[2]})
	}
	return out
}

// countCodes adds the statements' codes to numbers (prefix → its numbers).
func countCodes(numbers map[string]map[string]bool, ss []statement) {
	for _, s := range ss {
		for _, c := range s.codes {
			if numbers[c.prefix] == nil {
				numbers[c.prefix] = map[string]bool{}
			}
			numbers[c.prefix][c.num] = true
		}
	}
}

// seriesOf returns the prefixes that number a series of records.
func seriesOf(numbers map[string]map[string]bool) map[string]bool {
	out := map[string]bool{}
	for prefix, nums := range numbers {
		if len(nums) >= minSeries {
			out[prefix] = true
		}
	}
	return out
}

// otherRecord reports whether two statements are about different records of one
// series, so that both can be true ("L-096 is graded C", "L-104 is graded B"):
// each names a record the other does not.
func (m matcher) otherRecord(s, t statement) bool {
	for _, c := range s.codes {
		if !m.series[c.prefix] || slices.Contains(t.codes, c) {
			continue
		}
		if slices.ContainsFunc(t.codes, func(d code) bool { return d.prefix == c.prefix && !slices.Contains(s.codes, d) }) {
			return true
		}
	}
	return false
}
