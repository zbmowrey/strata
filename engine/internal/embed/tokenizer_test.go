package embed

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func smallTokenizer(t *testing.T, maxLen int) *Tokenizer {
	t.Helper()
	tok, err := LoadTokenizer("testdata/vocab-small.txt", maxLen)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestTokenizerEncode(t *testing.T) {
	t.Parallel()
	tok := smallTokenizer(t, 512)
	// ids: [CLS]=2 [SEP]=3 [UNK]=1, then line numbers in vocab-small.txt.
	for _, c := range []struct {
		in   string
		want []int32
	}{
		{"The cat sat.", []int32{2, 10, 11, 12, 5, 3}},
		{"unaffable running", []int32{2, 13, 14, 15, 16, 17, 3}},
		{"Café, Zürich — naïve?", []int32{2, 18, 6, 19, 1, 20, 7, 3}}, // accents stripped; em dash is punctuation (no vocab entry)
		{"中文hello", []int32{2, 21, 22, 23, 3}},                        // CJK split per character
		{"xyz cat", []int32{2, 1, 11, 3}},                             // unknown word → one [UNK]
		{"cat\u00a0\tsat\x00\u200b!", []int32{2, 11, 12, 8, 3}},       // NBSP/tab split; NUL and ZWSP (Cf) dropped
		{"", []int32{2, 3}},
		{strings.Repeat("a", 101), []int32{2, 1, 3}}, // > 100 chars → [UNK]
	} {
		if got := tok.Encode(c.in); !slices.Equal(got, c.want) {
			t.Errorf("Encode(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestTokenizerTruncates(t *testing.T) {
	t.Parallel()
	tok := smallTokenizer(t, 5)
	got := tok.Encode("the cat sat the cat sat")
	if want := []int32{2, 10, 11, 12, 3}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	// A multi-piece word crossing the limit is cut mid-word, as HF does.
	if got := smallTokenizer(t, 4).Encode("cat unaffable"); !slices.Equal(got, []int32{2, 11, 13, 3}) {
		t.Fatalf("got %v", got)
	}
}

func TestTokenizerErrors(t *testing.T) {
	t.Parallel()
	if _, err := NewTokenizer(strings.NewReader("a\nb\n"), 512); err == nil {
		t.Fatal("vocab without special tokens accepted")
	}
	if _, err := NewTokenizer(strings.NewReader("[CLS]\n[SEP]\n[UNK]\n"), 1); err == nil {
		t.Fatal("max length 1 accepted")
	}
	if _, err := LoadTokenizer("testdata/missing.txt", 8); !os.IsNotExist(unwrapAll(err)) {
		t.Fatalf("missing vocab: %v", err)
	}
}

func unwrapAll(err error) error {
	for {
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return err
		}
		err = u.Unwrap()
	}
}

func TestBasicTokenizeClasses(t *testing.T) {
	t.Parallel()
	if !isControl(0x0378) || isControl('a') || isControl('\n') || !isControl(0x7f) {
		t.Fatal("isControl")
	}
	if !isWhitespace('　') || isWhitespace('\v') {
		t.Fatal("isWhitespace")
	}
	if !isPunct('$') || !isPunct('¿') || isPunct('a') {
		t.Fatal("isPunct")
	}
	if !isCJK(0x4E2D) || isCJK('a') {
		t.Fatal("isCJK")
	}
}
