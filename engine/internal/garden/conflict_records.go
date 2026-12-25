package garden

import (
	"regexp"
	"slices"
	"strings"
)

// codeRE is a numbered name such as L-096: an upper-case prefix and a number.
var codeRE = regexp.MustCompile(`\b([A-Z]{1,6})-(\d+)\b`)

// minSeries is how many numbers a prefix must carry across an instance's claims
// to be a series of records (tickets, experiments, decisions). It is set above
// the few members of a family that is a value: AES-128 against AES-256, or
// the SHA variants.
const minSeries = 10

// dropCodes removes the record codes from the values of an instance's
// statements. Such a code names a record and measures nothing: "Evidence grade:
// L-096 C" and "Evidence grade: L-104 C" do not disagree. Every other value
// and the polarity stay, so two statements that cite different records
// ("60 seconds (ERG-12)", "90 seconds (ERG-34)") still clash.
func dropCodes(stmts [][]statement) {
	numbers := map[string]map[string]bool{} // lower-case prefix → its numbers
	for _, ss := range stmts {
		for _, s := range ss {
			for _, m := range codeRE.FindAllStringSubmatch(s.text, -1) {
				p := strings.ToLower(m[1])
				if numbers[p] == nil {
					numbers[p] = map[string]bool{}
				}
				numbers[p][m[2]] = true
			}
		}
	}
	isCode := func(v value) bool {
		p, num, ok := strings.Cut(v.num, "-")
		return ok && len(numbers[p]) >= minSeries && numbers[p][num]
	}
	for _, ss := range stmts {
		for i := range ss {
			ss[i].vals = slices.DeleteFunc(ss[i].vals, isCode)
		}
	}
}
