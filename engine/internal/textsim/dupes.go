package textsim

import (
	"slices"
	"strings"
)

// Duplicate thresholds (docs/spec/07-gardener.md §2, 14 §2): the gardener's
// merge-duplicates task, the dup/candidate lint rule and `strata new shard`
// all use them through Dupes (D-016: one implementation).
const (
	TitleDice   = 0.8
	BodyJaccard = 0.6
	// MinBodyWords skips bodies too short to compare meaningfully.
	MinBodyWords = 8
	lshBands     = 16 // 16 bands × 4 rows: candidate threshold ≈ 0.5
	// stopTrigram skips trigrams shared by more titles than this: they add
	// candidate pairs without discriminating.
	stopTrigram = 400
)

// Doc is one document as the duplicate detector sees it.
type Doc struct {
	ID      string
	Title   string
	Summary string // with Title, decides negation
	Body    string
	Aliases []string
	// Distinct lists ids reviewed and recorded as not duplicates of this
	// document (frontmatter distinct_from).
	Distinct []string
}

// Match is one likely duplicate: another document's index with the scores
// that matched. TitleDice is 1 for an alias collision; a zero score did not
// match.
type Match struct {
	Index       int
	TitleDice   float64
	BodyJaccard float64
}

// Pair is a likely duplicate pair of documents, A < B.
type Pair struct {
	A, B        int
	TitleDice   float64
	BodyJaccard float64
}

// Dupes indexes a corpus for duplicate detection: trigram postings over
// lowercase titles, aliases, and MinHash signatures bucketed by LSH bands.
type Dupes struct {
	buckets map[[2]uint64][]int
	post    map[string][]int
	pos     map[string]int // id → index
	alias   map[string]int // lowercase alias → index
	docs    []Doc
	sets    []map[string]bool
	sigs    []Signature
	hasSig  []bool
	neg     []bool
}

// NewDupes indexes docs (their order is the Index of matches and pairs).
func NewDupes(docs []Doc) *Dupes {
	d := &Dupes{
		docs: docs, sets: make([]map[string]bool, len(docs)), sigs: make([]Signature, len(docs)),
		hasSig: make([]bool, len(docs)), neg: make([]bool, len(docs)),
		post: map[string][]int{}, buckets: map[[2]uint64][]int{}, pos: make(map[string]int, len(docs)), alias: map[string]int{},
	}
	for i := range docs {
		x := &docs[i]
		d.sets[i] = Trigrams(strings.ToLower(x.Title))
		for t := range d.sets[i] {
			d.post[t] = append(d.post[t], i)
		}
		if _, dup := d.pos[x.ID]; !dup {
			d.pos[x.ID] = i
		}
		for _, a := range x.Aliases {
			d.alias[strings.ToLower(a)] = i
		}
		d.neg[i] = Negated(x.Title + " " + x.Summary)
		if d.sigs[i], d.hasSig[i] = bodySig(x.Body); d.hasSig[i] {
			for b, key := range Bands(&d.sigs[i], lshBands) {
				k := [2]uint64{uint64(b), key}
				d.buckets[k] = append(d.buckets[k], i)
			}
		}
	}
	return d
}

// Doc returns the indexed document at i.
func (d *Dupes) Doc(i int) Doc { return d.docs[i] }

func bodySig(body string) (Signature, bool) {
	if len(Words(body)) < MinBodyWords {
		return Signature{}, false
	}
	return MinHash(body)
}

// Pairs returns every likely duplicate pair in the corpus, sorted by (A, B).
// Pairs whose negation differs (a contradiction, not a duplicate) and pairs
// recorded in distinct_from are left out.
func (d *Dupes) Pairs() []Pair {
	scores := map[[2]int]*Pair{}
	get := func(a, b int) *Pair {
		k := [2]int{min(a, b), max(a, b)}
		if scores[k] == nil {
			scores[k] = &Pair{A: k[0], B: k[1]}
		}
		return scores[k]
	}
	d.titlePairs(get)
	d.bodyPairs(get)
	out := make([]Pair, 0, len(scores))
	for _, p := range scores {
		if d.comparable(p.A, d.docs[p.B], d.neg[p.B]) {
			out = append(out, *p)
		}
	}
	slices.SortFunc(out, func(a, b Pair) int {
		if a.A != b.A {
			return a.A - b.A
		}
		return a.B - b.B
	})
	return out
}

// titlePairs scores pairs whose titles match (Dice ≥ TitleDice) or where one
// lists the other's id as an alias (Dice 1).
func (d *Dupes) titlePairs(get func(a, b int) *Pair) {
	for i := range d.docs {
		for j, n := range d.sharedTrigrams(d.sets[i], func(j int) bool { return j > i }) {
			if dice := diceOf(n, d.sets[i], d.sets[j]); dice >= TitleDice {
				get(i, j).TitleDice = dice
			}
		}
		for _, a := range d.docs[i].Aliases {
			if j, ok := d.pos[strings.ToLower(a)]; ok && j != i {
				get(i, j).TitleDice = 1
			}
		}
	}
}

// bodyPairs scores pairs sharing an LSH bucket whose MinHash Jaccard is ≥
// BodyJaccard.
func (d *Dupes) bodyPairs(get func(a, b int) *Pair) {
	checked := map[[2]int]bool{}
	for _, ids := range d.buckets {
		for x, i := range ids {
			for _, j := range ids[x+1:] {
				k := [2]int{min(i, j), max(i, j)}
				if checked[k] {
					continue
				}
				checked[k] = true
				if jac := Jaccard(&d.sigs[i], &d.sigs[j]); jac >= BodyJaccard {
					get(i, j).BodyJaccard = jac
				}
			}
		}
	}
}

// Similar returns the indexed documents that q likely duplicates, sorted
// by index. A document with q's id is q itself and never matches; distinct_from
// on either side and a negation mismatch exclude a match, as in Pairs.
func (d *Dupes) Similar(q Doc) []Match {
	found := map[int]*Match{}
	get := func(j int) *Match {
		if found[j] == nil {
			found[j] = &Match{Index: j}
		}
		return found[j]
	}
	other := func(j int) bool { return d.docs[j].ID != q.ID }
	set := Trigrams(strings.ToLower(q.Title))
	for j, n := range d.sharedTrigrams(set, other) {
		if dice := diceOf(n, set, d.sets[j]); dice >= TitleDice {
			get(j).TitleDice = dice
		}
	}
	d.aliasMatches(q, get)
	d.bodyMatches(q, other, get)
	neg := Negated(q.Title + " " + q.Summary)
	out := make([]Match, 0, len(found))
	for j, m := range found {
		if d.comparable(j, q, neg) {
			out = append(out, *m)
		}
	}
	slices.SortFunc(out, func(a, b Match) int { return a.Index - b.Index })
	return out
}

// bodyMatches scores the documents sharing an LSH bucket with q's body.
func (d *Dupes) bodyMatches(q Doc, other func(int) bool, get func(int) *Match) {
	sig, ok := bodySig(q.Body)
	if !ok {
		return
	}
	checked := map[int]bool{}
	for b, key := range Bands(&sig, lshBands) {
		for _, j := range d.buckets[[2]uint64{uint64(b), key}] {
			if checked[j] || !other(j) {
				continue
			}
			checked[j] = true
			if jac := Jaccard(&sig, &d.sigs[j]); jac >= BodyJaccard {
				get(j).BodyJaccard = jac
			}
		}
	}
}

// aliasMatches records alias collisions: q's id is another document's alias,
// or one of q's aliases is another document's id.
func (d *Dupes) aliasMatches(q Doc, get func(int) *Match) {
	if j, ok := d.alias[strings.ToLower(q.ID)]; ok && d.docs[j].ID != q.ID {
		get(j).TitleDice = 1
	}
	for _, a := range q.Aliases {
		if j, ok := d.pos[strings.ToLower(a)]; ok && d.docs[j].ID != q.ID {
			get(j).TitleDice = 1
		}
	}
}

// comparable reports whether docs[i] and q may be duplicates: the same
// negation, and no distinct_from record between them.
func (d *Dupes) comparable(i int, q Doc, qNeg bool) bool {
	return d.neg[i] == qNeg && !Distinct(d.docs[i], q)
}

// Distinct reports whether either document records the other in
// distinct_from (a reviewed non-duplicate).
func Distinct(a, b Doc) bool {
	return slices.Contains(a.Distinct, b.ID) || slices.Contains(b.Distinct, a.ID)
}

// sharedTrigrams counts, per indexed title accepted by keep, the trigrams it
// shares with set (skipping trigrams too common to discriminate).
func (d *Dupes) sharedTrigrams(set map[string]bool, keep func(int) bool) map[int]int {
	shared := map[int]int{}
	for t := range set {
		if len(d.post[t]) > stopTrigram {
			continue
		}
		for _, j := range d.post[t] {
			if keep(j) {
				shared[j]++
			}
		}
	}
	return shared
}

func diceOf(shared int, a, b map[string]bool) float64 {
	return 2 * float64(shared) / float64(len(a)+len(b))
}

// negations mark a claim as negated; a negated twin of a claim is a
// contradiction (the gardener's resolve-conflict), not a duplicate.
var negations = []string{"not", "never", "no", "don't", "dont", "doesn't", "avoid", "without", "cannot", "can't"}

// Negated reports whether text holds a negation word.
func Negated(text string) bool {
	for _, w := range strings.Fields(strings.ToLower(text)) {
		if slices.Contains(negations, strings.Trim(w, ".,;:!?`'\"()")) {
			return true
		}
	}
	return false
}
