package garden

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/index"
	"github.com/zbmowrey/strata/engine/internal/textsim"
)

// Kinds of disagreement between two aligned statements (evidence.differs).
const (
	differsPolarity = "polarity" // one says it, the other negates it
	differsValue    = "value"    // the same statement with a different value
)

// restatedOverlap is the share of two statements' distinct words that both must
// hold for a reworded value pair (restated).
const restatedOverlap = 0.4

// conflicts: active claims (fact, standard, gotcha) about the same code or
// topic (related) that hold two statements making the same claim (sameClaim)
// which disagree: one is negated (a negation word or an antonym such as
// disabled for enabled) and the other is not, or each holds a value of one
// unit the other lacks (60 seconds against 90 seconds). A value pair may also be
// worded differently on each side (restated). Sharing a topic is not enough: a
// broad shard shares topic and tags with every shard of its area.
// The agent confirms before acting (risk high).
func (r *run) conflicts() error {
	m := matcherOf(&r.inst.Config.Garden)
	var claims []*index.Record
	var stmts [][]statement
	for _, rec := range r.data.shards {
		if rec.Status == "active" && (rec.Type == "fact" || rec.Type == "standard" || rec.Type == "gotcha") {
			claims = append(claims, rec)
			stmts = append(stmts, statements(rec, m.minShared))
		}
	}
	for i, a := range claims {
		for j := i + 1; j < len(claims); j++ {
			b := claims[j]
			if !related(a, b) || compatible(a, b) {
				continue
			}
			sa, sb, kind, ok := m.clash(stmts[i], stmts[j])
			if !ok {
				continue
			}
			r.add(newTask(ResolveConflict, High, "confirm the contradiction from code or sources; correct the weaker claim or raise a question",
				[]string{a.ID, b.ID}, map[string]any{"titles": []string{a.Title, b.Title}, "claims": []string{sa.text, sb.text}, "differs": kind}))
		}
	}
	return nil
}

// compatible reports whether either shard records, in compatible_with, that it
// was reviewed against the other and does not contradict it. This is how a
// resolved false positive stays resolved instead of returning on every plan.
func compatible(a, b *index.Record) bool {
	return listsID(a, b.ID) || listsID(b, a.ID)
}

func listsID(r *index.Record, id string) bool {
	return slices.Contains(metaStrings(r, "compatible_with"), id)
}

// related: a shared applies_to glob, or the same domain and topic with at
// least two shared tags.
func related(a, b *index.Record) bool {
	for _, g := range a.AppliesTo {
		if slices.Contains(b.AppliesTo, g) {
			return true
		}
	}
	if a.Domain != b.Domain || a.Topic != b.Topic {
		return false
	}
	n := 0
	for _, t := range a.Tags {
		if slices.Contains(b.Tags, t) {
			n++
		}
	}
	return n >= 2
}

// matcher holds the [garden] conflict_* thresholds.
type matcher struct {
	minShared int // conflict_min_shared_words
	maxDiff   int // conflict_max_word_diff
	maxExtra  int // conflict_max_extra_words
}

func matcherOf(g *config.Garden) matcher {
	return matcher{minShared: g.ConflictMinSharedWords, maxDiff: g.ConflictMaxWordDiff, maxExtra: g.ConflictMaxExtraWords}
}

// sameClaim reports whether two statements make the same claim: at least
// minShared shared content words, and either at most maxDiff words that are
// in only one of them, or one's words all in the other, which adds at most
// maxExtra (a qualifier: "between runs", "since the upgrade"). A swapped
// word ("job start" against "job payloads") is a different claim.
func (m matcher) sameClaim(s, t statement) bool {
	shared, onlyS, onlyT := overlap(s.words, t.words)
	if shared < m.minShared {
		return false
	}
	return onlyS+onlyT <= m.maxDiff || min(onlyS, onlyT) == 0 && max(onlyS, onlyT) <= m.maxExtra
}

// restated reports whether two statements state different values of one thing
// in different words ("remembers idempotency ids for 36 hours", "idempotency
// window is 60 hours"). Wording is weaker evidence here than in sameClaim, so
// both sides must state a unit and have the same polarity. One word swapped in
// otherwise equal wording ("read timeout", "write timeout") names another thing.
func restated(s, t statement) bool {
	if s.neg != t.neg || !unitValuesDiffer(s.vals, t.vals) || oneSwapped(s.order, t.order) {
		return false
	}
	shared, onlyS, onlyT := overlap(s.words, t.words)
	return shared >= 2 && float64(shared) >= restatedOverlap*float64(shared+onlyS+onlyT)
}

// oneSwapped reports whether two word sequences differ in exactly one place.
func oneSwapped(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	n := 0
	for i := range a {
		if a[i] != b[i] {
			n++
		}
	}
	return n == 1
}

// clash finds the first pair of statements, one from each side, that make
// the same claim and disagree in polarity or value, or else the first that
// restate one claim with another value.
func (m matcher) clash(as, bs []statement) (a, b statement, kind string, ok bool) {
	for _, s := range as {
		for _, t := range bs {
			if !m.sameClaim(s, t) {
				continue
			}
			switch {
			case s.neg != t.neg:
				return s, t, differsPolarity, true
			case valuesDiffer(s.vals, t.vals):
				return s, t, differsValue, true
			}
		}
	}
	for _, s := range as {
		for _, t := range bs {
			if restated(s, t) {
				return s, t, differsValue, true
			}
		}
	}
	return statement{}, statement{}, "", false
}

// overlap counts the shared words of two sorted, distinct word lists and
// the words only in each.
func overlap(a, b []string) (shared, onlyA, onlyB int) {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch c := strings.Compare(a[i], b[j]); {
		case c == 0:
			shared++
			i++
			j++
		case c < 0:
			onlyA++
			i++
		default:
			onlyB++
			j++
		}
	}
	return shared, onlyA + len(a) - i, onlyB + len(b) - j
}

// value is a number with the unit that follows it, if any.
type value struct{ num, unit string }

// valuesDiffer reports whether each side holds a value the other lacks, in
// one unit (60 seconds against 90 seconds; 30 minutes against 8 hours; see
// sameUnit). A
// subset (ports 80 and 443 against port 443) agrees, and values in different
// units (120 seconds against 200 MB) are different attributes.
func valuesDiffer(a, b []value) bool {
	for _, x := range a {
		if slices.Contains(b, x) {
			continue
		}
		for _, y := range b {
			if !slices.Contains(a, y) && sameUnit(x.unit, y.unit) {
				return true
			}
		}
	}
	return false
}

// unitValuesDiffer is valuesDiffer over the values that state a unit.
func unitValuesDiffer(a, b []value) bool {
	bare := func(v value) bool { return v.unit == "" }
	return valuesDiffer(slices.DeleteFunc(slices.Clone(a), bare), slices.DeleteFunc(slices.Clone(b), bare))
}

// sameUnit: units of one class, or a side without a unit (the word after
// a number is not always its unit: "22 since the upgrade").
func sameUnit(u, v string) bool {
	return u == "" || v == "" || unitClass(u) == unitClass(v)
}

// unitClass folds units of one dimension together, so a limit stated in
// minutes and one stated in hours are compared.
func unitClass(u string) string {
	if c, ok := unitClasses[u]; ok {
		return c
	}
	return u
}

var unitClasses = func() map[string]string {
	m := map[string]string{}
	for class, units := range map[string]string{
		"time": "ms millisecond milliseconds s sec secs second seconds m min mins minute minutes h hr hrs hour hours d day days week weeks month months",
		"size": "b byte bytes kb kib mb mib gb gib tb tib",
	} {
		for _, u := range strings.Fields(units) {
			m[u] = class
		}
	}
	return m
}()

// statement is one clause of a shard reduced to what is compared.
type statement struct {
	text  string
	words []string // sorted distinct content words, stemmed; no negations, values or stop words
	order []string // the same words as written, repeats kept
	vals  []value
	neg   bool // an odd number of negation words and negative antonyms
}

var (
	wikilink = regexp.MustCompile(`\[\[[^\]]*\]\]`)
	codeSpan = regexp.MustCompile("`[^`]+`")
	// clauseEnd splits sentences and the clauses a comma or semicolon
	// separates, so a second clause's negation does not cancel the first's.
	clauseEnd = regexp.MustCompile(`[.;!?](\s+|$)|,\s+`)
	bullet    = regexp.MustCompile(`^([-*+]|\d+[.)])\s+`)
)

// statements splits a shard's title, summary and body into clauses with at
// least minWords content words. Fenced code and headings are skipped.
func statements(rec *index.Record, minWords int) []statement {
	texts := append([]string{rec.Title}, clauseEnd.Split(rec.Summary, -1)...)
	fence := false
	for _, line := range strings.Split(rec.Body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = !fence
			continue
		}
		if fence || strings.HasPrefix(line, "#") {
			continue
		}
		line = bullet.ReplaceAllString(strings.ReplaceAll(line, "|", " "), "")
		texts = append(texts, clauseEnd.Split(line, -1)...)
	}
	var out []statement
	seen := map[string]bool{}
	for _, t := range texts {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		if s := parseStatement(t); len(s.words) >= minWords {
			out = append(out, s)
		}
	}
	return out
}

// parseStatement tokenises text into content words, values and polarity.
func parseStatement(text string) statement {
	s := statement{text: text}
	words := map[string]bool{}
	// A code span is one opaque name: `use-flash-toast` is not three
	// words, and the number in `max_size=20` is not a stated value.
	text = codeSpan.ReplaceAllStringFunc(wikilink.ReplaceAllString(text, " "), func(c string) string {
		w := "`" + strings.ToLower(strings.Trim(c, "`"))
		words[w] = true
		s.order = append(s.order, w)
		return " "
	})
	toks := tokens(text)
	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		switch {
		case strings.HasPrefix(tok, "§"):
			// a section reference names where a claim is, not a value
		case negation(tok):
			s.neg = !s.neg
		case hasDigit(tok):
			i = s.addValue(toks, i)
		default:
			s.addWords(tok, words)
		}
	}
	for w := range words {
		s.words = append(s.words, w)
	}
	slices.Sort(s.words)
	return s
}

// addValue records the value at toks[i], taking the next token as its unit
// when it is a content word, and returns the index of the last token used.
func (s *statement) addValue(toks []string, i int) int {
	v := value{num: toks[i]}
	if n := i + 1; n < len(toks) && !hasDigit(toks[n]) && !negation(toks[n]) && !conflictStop[toks[n]] {
		v.unit = stem(toks[n])
		i = n
	}
	if !slices.Contains(s.vals, v) {
		s.vals = append(s.vals, v)
	}
	return i
}

// addWords adds tok's content words, folding a negative antonym onto its
// positive member and flipping the polarity.
func (s *statement) addWords(tok string, words map[string]bool) {
	for _, w := range textsim.Words(tok) {
		if base, ok := antonyms[w]; ok {
			s.neg = !s.neg
			w = base
		}
		if !conflictStop[w] {
			w = stem(w)
			words[w] = true
			s.order = append(s.order, w)
		}
	}
}

// tokens splits text on spaces and on punctuation that never joins a value,
// lower-cased, with curly apostrophes made straight.
func tokens(text string) []string {
	text = strings.ToLower(strings.ReplaceAll(text, "’", "'"))
	var out []string
	for _, f := range strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",;()[]{}\"`*<>=", r)
	}) {
		if f = strings.Trim(f, ".:!?'/-_"); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// stem folds a plural or third-person -s (runs/run, retries/retry).
func stem(w string) string {
	switch {
	case len(w) > 4 && strings.HasSuffix(w, "ies"):
		return w[:len(w)-3] + "y"
	case len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "us") && !strings.HasSuffix(w, "is"):
		return w[:len(w)-1]
	}
	return w
}

func negation(tok string) bool {
	return conflictNegations[tok] || strings.HasSuffix(tok, "n't")
}

func hasDigit(s string) bool { return strings.ContainsFunc(s, unicode.IsDigit) }

var conflictNegations = map[string]bool{"not": true, "never": true, "no": true, "dont": true, "avoid": true, "without": true, "cannot": true, "nor": true, "none": true}

// antonyms maps the negative member of a yes/no word pair to its positive
// member; meeting one flips the statement's polarity.
var antonyms = func() map[string]string {
	m := map[string]string{}
	for _, pair := range strings.Fields(`disabled:enabled disable:enable disables:enables
		optional:required forbidden:allowed disallowed:allowed prohibited:allowed denied:allowed
		deny:allow disallow:allow false:true exclude:include excluded:included reject:accept
		rejected:accepted unsupported:supported invalid:valid unsafe:safe unnecessary:necessary after:before`) {
		neg, pos, _ := strings.Cut(pair, ":")
		m[neg] = pos
	}
	return m
}()

// conflictStop are words that carry no claim of their own: articles,
// prepositions, auxiliaries, modals and quantifiers.
var conflictStop = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`a an the is are was were be been being am to of in on at by for from with as into onto
		and or but if it its this that these those there here than then so also only
		do does did done has have had will would shall should must can could may might
		always every each all any some per`) {
		m[w] = true
	}
	return m
}()
