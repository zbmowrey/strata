package search

import (
	"context"
	"strings"
	"testing"
)

func TestGateRare(t *testing.T) {
	t.Parallel()
	_, ix := openFixture(t)
	s := New(ix)
	q, err := Parse("pytest fixture teardown hangs")
	if err != nil {
		t.Fatal(err)
	}
	full := relaxedExpr(q, nil)
	s.cfg.RelaxGateDF = 0.5
	got, err := s.gateRare(context.Background(), q, nil, full)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, "AND ("+full+")") || !strings.HasPrefix(got, "(") {
		t.Fatalf("gated expr = %q, want (rare…) AND (%s)", got, full)
	}
	s.cfg.RelaxGateDF = 1e-9 // limit < 1 doc: gate disabled
	if got, _ := s.gateRare(context.Background(), q, nil, full); got != full {
		t.Fatalf("tiny gate should leave the expression unchanged: %q", got)
	}
}
