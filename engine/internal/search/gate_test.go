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
	s.gateMinDF = 1 // the fixture is small; exercise the gate itself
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

// TestGateRareOffOnSmallCorpus checks that the default floor keeps the gate
// off when its df limit would be a handful of documents (know: 0.01 of ~100
// docs gated relaxed search down to df=1 terms).
func TestGateRareOffOnSmallCorpus(t *testing.T) {
	t.Parallel()
	_, ix := openFixture(t)
	s := New(ix)
	q, err := Parse("pytest fixture teardown hangs")
	if err != nil {
		t.Fatal(err)
	}
	full := relaxedExpr(q, nil)
	s.cfg.RelaxGateDF = 0.5
	if got, _ := s.gateRare(context.Background(), q, nil, full); got != full {
		t.Fatalf("gate engaged below relaxGateMinDF: %q", got)
	}
}
