package search

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func plain(words ...string) Query {
	var q Query
	for _, w := range words {
		q.Groups = append(q.Groups, Group{Alts: []Term{{Text: w}}})
	}
	return q
}

func TestMergePhrasesLongestMatch(t *testing.T) {
	t.Parallel()
	syn := ParseSynonyms([]byte("rabbitmq, the message queue, amqp broker\nqueue, backlog\n"))
	got := mergePhrases(plain("does", "x", "use", "the", "message", "queue"), syn)
	want := []Group{
		{Alts: []Term{{Text: "does"}}},
		{Alts: []Term{{Text: "x"}}},
		{Alts: []Term{{Text: "use"}}},
		{Alts: []Term{{Text: "the message queue", Phrase: true}, {Text: "rabbitmq", Phrase: true}, {Text: "amqp broker", Phrase: true}}},
	}
	if diff := cmp.Diff(want, got.Groups); diff != "" {
		t.Fatalf("merge (-want +got):\n%s", diff)
	}
}

func TestMergePhrasesLeavesNonPlainTokens(t *testing.T) {
	t.Parallel()
	syn := ParseSynonyms([]byte("message queue, rabbitmq\n"))
	q := plain("message", "queue")
	q.Groups[1].Alts[0].Prefix = true // "queue*" is not a plain token
	if got := mergePhrases(q, syn); len(got.Groups) != 2 {
		t.Fatalf("prefix token was merged: %+v", got.Groups)
	}
	neg := plain("message", "queue")
	neg.Groups[0].Neg = true
	if got := mergePhrases(neg, syn); len(got.Groups) != 2 {
		t.Fatalf("negated token was merged: %+v", got.Groups)
	}
	if got := mergePhrases(plain("unrelated", "words"), syn); len(got.Groups) != 2 {
		t.Fatalf("non-synonym run merged: %+v", got.Groups)
	}
}

func TestFTSExprWithMergedPhrase(t *testing.T) {
	t.Parallel()
	syn := ParseSynonyms([]byte("rabbitmq, the message queue\n"))
	expr, _, _ := ftsExpr(mergePhrases(plain("x", "the", "message", "queue"), syn), syn)
	want := `("x") AND ("the message queue" OR "rabbitmq")`
	if expr != want {
		t.Fatalf("expr = %s, want %s", expr, want)
	}
}
