package embed

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// maxWordChars is BERT's max_input_chars_per_word: longer words become [UNK].
const maxWordChars = 100

// Tokenizer is a BERT WordPiece tokenizer, uncased with accent stripping, as
// HF BertTokenizer(do_lower_case=True) configures it for bge-small-en-v1.5.
type Tokenizer struct {
	vocab         map[string]int32
	cls, sep, unk int32
	maxLen        int
}

// LoadTokenizer reads a vocab.txt (one token per line; the line number is the id).
func LoadTokenizer(path string, maxLen int) (*Tokenizer, error) {
	f, err := os.Open(path) //nolint:gosec // G304: vocab file inside the verified model directory
	if err != nil {
		return nil, fmt.Errorf("open vocab: %w", err)
	}
	defer func() { _ = f.Close() }()
	return NewTokenizer(f, maxLen)
}

// NewTokenizer reads a vocabulary; maxLen bounds encoded sequences (with
// [CLS] and [SEP]).
func NewTokenizer(r io.Reader, maxLen int) (*Tokenizer, error) {
	t := &Tokenizer{vocab: make(map[string]int32, 32000), maxLen: maxLen}
	sc := bufio.NewScanner(r)
	var i int32
	for sc.Scan() {
		t.vocab[strings.TrimRight(sc.Text(), "\r")] = i
		i++
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read vocab: %w", err)
	}
	var ok [3]bool
	t.cls, ok[0] = t.vocab["[CLS]"]
	t.sep, ok[1] = t.vocab["[SEP]"]
	t.unk, ok[2] = t.vocab["[UNK]"]
	if !ok[0] || !ok[1] || !ok[2] {
		return nil, errors.New("vocab lacks [CLS], [SEP] or [UNK]")
	}
	if maxLen < 2 {
		return nil, fmt.Errorf("tokenizer max length %d < 2", maxLen)
	}
	return t, nil
}

// Encode returns [CLS] wordpieces… [SEP], truncated to the max length.
func (t *Tokenizer) Encode(text string) []int32 {
	ids := []int32{t.cls}
	limit := t.maxLen - 1
	for _, w := range basicTokenize(text) {
		if len(ids) >= limit {
			break
		}
		ids = t.wordPiece(ids, w)
	}
	if len(ids) > limit {
		ids = ids[:limit]
	}
	return append(ids, t.sep)
}

// wordPiece appends w's greedy longest-match-first pieces (or [UNK]).
func (t *Tokenizer) wordPiece(ids []int32, w string) []int32 {
	rs := []rune(w)
	if len(rs) > maxWordChars {
		return append(ids, t.unk)
	}
	n := len(ids)
	for start := 0; start < len(rs); {
		end := len(rs)
		found := int32(-1)
		for ; start < end; end-- {
			s := string(rs[start:end])
			if start > 0 {
				s = "##" + s
			}
			if id, ok := t.vocab[s]; ok {
				found = id
				break
			}
		}
		if found < 0 {
			return append(ids[:n], t.unk)
		}
		ids = append(ids, found)
		start = end
	}
	return ids
}

// basicTokenize mirrors BERT's BasicTokenizer: drop control characters,
// split on whitespace, lowercase, strip accents (NFD minus combining marks),
// and split punctuation and CJK ideographs into their own tokens.
func basicTokenize(text string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, string(cur))
			cur = cur[:0]
		}
	}
	emit := func(r rune) {
		if isPunct(r) || isCJK(r) {
			flush()
			words = append(words, string(r))
			return
		}
		cur = append(cur, r)
	}
	for _, r := range text {
		switch {
		case r == 0 || r == unicode.ReplacementChar:
		case isWhitespace(r):
			flush()
		case isControl(r):
		default:
			r = unicode.ToLower(r)
			if r < unicode.MaxASCII {
				emit(r)
				continue
			}
			for _, d := range norm.NFD.String(string(r)) {
				if !unicode.Is(unicode.Mn, d) {
					emit(d)
				}
			}
		}
	}
	flush()
	return words
}

// isWhitespace is BERT's whitespace: space, \t, \n, \r and category Zs.
func isWhitespace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || unicode.Is(unicode.Zs, r)
}

// isControl is BERT's control test: any category C* (including unassigned
// code points), except the whitespace controls.
func isControl(r rune) bool {
	if r == '\t' || r == '\n' || r == '\r' {
		return false
	}
	if unicode.Is(unicode.C, r) {
		return true
	}
	return r >= unicode.MaxASCII && !unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S, unicode.Z)
}

// isPunct is BERT's punctuation: every non-alphanumeric ASCII symbol plus category P*.
func isPunct(r rune) bool {
	if (r >= 33 && r <= 47) || (r >= 58 && r <= 64) || (r >= 91 && r <= 96) || (r >= 123 && r <= 126) {
		return true
	}
	return unicode.IsPunct(r)
}

// cjkRanges are CJK Unified Ideographs (BERT's _is_chinese_char ranges).
var cjkRanges = [][2]rune{
	{0x4E00, 0x9FFF},
	{0x3400, 0x4DBF},
	{0x20000, 0x2A6DF},
	{0x2A700, 0x2B73F},
	{0x2B740, 0x2B81F},
	{0x2B820, 0x2CEAF},
	{0xF900, 0xFAFF},
	{0x2F800, 0x2FA1F},
}

// isCJK reports a CJK ideograph.
func isCJK(r rune) bool {
	for _, rg := range cjkRanges {
		if r >= rg[0] && r <= rg[1] {
			return true
		}
	}
	return false
}
