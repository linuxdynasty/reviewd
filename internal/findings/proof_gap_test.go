package findings

import "testing"

func proofGapFinding(class, file string) Finding {
	quote := "the count is 7"
	if file == "a.go" {
		quote = "var added = 2" // line 2 of a.go is in the diff, so it would be inline
	}
	return Finding{
		Severity: "P1", Confidence: "high", Class: class, Title: "No live proof",
		File: file, Line: 2, Quote: quote,
		Contract: "Integration proof is required.", Verification: "Read the PR body.", Fix: "Run it.",
	}
}

// A finding that only says proof is absent describes the evidence, not the
// code, so it cannot block and never opens an inline review thread.
func TestRuntimeProofGapFindingNeverBlocks(t *testing.T) {
	for _, file := range []string{"notes.md", "a.go"} {
		got := proofCheck(Report{Verdict: "ok", Findings: []Finding{proofGapFinding("runtime-proof-gap", file)}}, nil)
		if c := got.Counts(); c.P0+c.P1+c.P2 != 0 || c.P3 != 1 {
			t.Errorf("%s: counts = %+v, want the proof gap downgraded to P3", file, c)
		}
		if len(got.Inline) != 0 {
			t.Errorf("%s: inline = %d, want none: a proof gap must not open a review thread", file, len(got.Inline))
		}
	}
}

func TestMissingProofClassIsAlsoAProofGap(t *testing.T) {
	got := proofCheck(Report{Verdict: "ok", Findings: []Finding{proofGapFinding("missing-proof", "a.go")}}, nil)
	if c := got.Counts(); c.P1 != 0 || c.P3 != 1 || len(got.Inline) != 0 {
		t.Errorf("counts = %+v inline = %d, want a P3 body finding", c, len(got.Inline))
	}
}

func TestProofGapClassMatchIsCaseInsensitiveAndExact(t *testing.T) {
	got := proofCheck(Report{Verdict: "ok", Findings: []Finding{proofGapFinding("Runtime-Proof-Gap", "a.go")}}, nil)
	if c := got.Counts(); c.P1 != 0 || c.P3 != 1 {
		t.Errorf("mixed case: counts = %+v, want P3", c)
	}
	for _, cls := range []string{
		"proof-gap", "unverified-proof", "unrun-proof",
		"missing-live-proof", "missing-runtime-proof", "untested-proof",
		"pending-ci", "pending-proof",
	} {
		got = proofCheck(Report{Verdict: "ok", Findings: []Finding{proofGapFinding(cls, "a.go")}}, nil)
		if c := got.Counts(); c.P1 != 0 || c.P3 != 1 || len(got.Inline) != 0 {
			t.Errorf("%s: counts = %+v inline = %d, want P3 body-only", cls, c, len(got.Inline))
		}
	}
	for _, cls := range []string{"false-green-proof", "evidence-overclaim"} {
		got = proofCheck(Report{Verdict: "ok", Findings: []Finding{proofGapFinding(cls, "a.go")}}, nil)
		if c := got.Counts(); c.P1 != 1 {
			t.Errorf("%s: counts = %+v, want it to keep its P1 grade", cls, c)
		}
	}
}
