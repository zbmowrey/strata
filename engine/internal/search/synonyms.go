package search

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"strings"
)

// Synonyms maps a lowercase term to its alternatives.
type Synonyms map[string][]string

// LoadSynonyms reads a synonyms file: one comma-separated group per line,
// `#` comments. A missing file yields an empty set.
func LoadSynonyms(path string) (Synonyms, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: path comes from the instance config
	if err != nil {
		if os.IsNotExist(err) {
			return Synonyms{}, nil
		}
		return nil, fmt.Errorf("read synonyms: %w", err)
	}
	return ParseSynonyms(raw), nil
}

// ParseSynonyms parses synonym groups.
func ParseSynonyms(raw []byte) Synonyms {
	s := Synonyms{}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		var group []string
		for _, t := range strings.Split(line, ",") {
			if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
				group = append(group, t)
			}
		}
		for _, t := range group {
			for _, o := range group {
				if o != t && !contains(s[t], o) {
					s[t] = append(s[t], o)
				}
			}
		}
	}
	return s
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// maxPhrase is the longest synonym phrase matched in a query (tokens).
const maxPhrase = 4

// mergePhrases joins runs of 2..maxPhrase plain query tokens that spell a
// synonym-group phrase into one group whose alternatives are the phrase and
// its synonyms, all matched as FTS phrases. Longest match wins, left to right.
func mergePhrases(q Query, syn Synonyms) Query {
	out := q
	out.Groups = nil
	gs := q.Groups
	for i := 0; i < len(gs); {
		n, alts := phraseAt(gs, i, syn)
		if n == 0 {
			out.Groups = append(out.Groups, gs[i])
			i++
			continue
		}
		g := Group{}
		for _, a := range alts {
			g.Alts = append(g.Alts, Term{Text: a, Phrase: true})
		}
		out.Groups = append(out.Groups, g)
		i += n
	}
	return out
}

func plainToken(g Group) (string, bool) {
	if g.Neg || len(g.Alts) != 1 || g.Alts[0].Phrase || g.Alts[0].Prefix {
		return "", false
	}
	return strings.ToLower(g.Alts[0].Text), true
}

func phraseAt(gs []Group, i int, syn Synonyms) (int, []string) {
	for n := min(maxPhrase, len(gs)-i); n >= 2; n-- {
		words := make([]string, 0, n)
		for _, g := range gs[i : i+n] {
			w, ok := plainToken(g)
			if !ok {
				break
			}
			words = append(words, w)
		}
		if len(words) != n {
			continue
		}
		phrase := strings.Join(words, " ")
		if alts, ok := syn[phrase]; ok {
			return n, append([]string{phrase}, alts...)
		}
	}
	return 0, nil
}
