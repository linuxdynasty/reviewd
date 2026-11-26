package findings

import (
	"strings"
	"testing"
)

func proofCheck(rep Report, required []string) Checked {
	return CheckWithProof(rep, ParseDiff(sampleDiff), fakeSource{"a.go": fileA, "notes.md": {"# Notes", "the count is 7"}}, required)
}

func TestMissingRequiredProofRowIsReported(t *testing.T) {
	got := proofCheck(Report{Verdict: "ok"}, []string{"contention"})
	if len(got.MissingProof) != 1 || !strings.Contains(got.MissingProof[0], "contention") {
		t.Fatalf("MissingProof = %v, want the contention row named", got.MissingProof)
	}
}

func TestSatisfiedProofRowNeedsEvidence(t *testing.T) {
	rep := Report{Verdict: "ok", Proof: []ProofRow{{Requirement: "contention", Status: "satisfied"}}}
	if got := proofCheck(rep, []string{"contention"}); len(got.MissingProof) != 1 {
		t.Fatalf("MissingProof = %v, want an un-evidenced satisfied row to count as missing", got.MissingProof)
	}
	rep.Proof[0].Evidence = "CI check 'reducer contention gate' success on this head"
	if got := proofCheck(rep, []string{"contention"}); len(got.MissingProof) != 0 {
		t.Fatalf("MissingProof = %v, want none", got.MissingProof)
	}
}

func TestSkippedAndMissingStatusesCountAsMissing(t *testing.T) {
	for _, status := range []string{"missing", "skipped", "bogus"} {
		rep := Report{Verdict: "ok", Proof: []ProofRow{{Requirement: "live-postgres", Status: status, Evidence: "no DSN in the sandbox"}}}
		if got := proofCheck(rep, []string{"live-postgres"}); len(got.MissingProof) != 1 {
			t.Errorf("status %q: MissingProof = %v, want 1 (a skipped live tier is a missing tier)", status, got.MissingProof)
		}
	}
}

func TestNotApplicableNeedsAReason(t *testing.T) {
	rep := Report{Verdict: "ok", Proof: []ProofRow{{Requirement: "flow-diagram", Status: "not_applicable"}}}
	if got := proofCheck(rep, []string{"flow-diagram"}); len(got.MissingProof) != 1 {
		t.Fatalf("MissingProof = %v, want a reasonless not_applicable to count as missing", got.MissingProof)
	}
	rep.Proof[0].Evidence = "No topology change: the diff rewords one stage-internal query."
	if got := proofCheck(rep, []string{"flow-diagram"}); len(got.MissingProof) != 0 {
		t.Fatalf("MissingProof = %v, want none", got.MissingProof)
	}
}

func TestNoRequirementsMeansNoMissingProof(t *testing.T) {
	if got := proofCheck(Report{Verdict: "ok"}, nil); len(got.MissingProof) != 0 {
		t.Fatalf("MissingProof = %v, want none for a change that owes no proof", got.MissingProof)
	}
}

func TestMarkdownProseFindingIsCappedAtP3(t *testing.T) {
	f := Finding{
		Severity: "P1", Confidence: "high", Class: "documentation-drift", Title: "Stale count in the notes",
		File: "notes.md", Line: 2, Quote: "the count is 7",
		Contract: "Docs must match the code.", Verification: "Counted with rg -c.", Fix: "Update the count.",
	}
	got := proofCheck(Report{Verdict: "ok", Findings: []Finding{f}}, nil)
	if c := got.Counts(); c.P1 != 0 || c.P3 != 1 {
		t.Fatalf("counts = %+v, want the prose finding downgraded to P3", c)
	}
}

func TestMarkdownEvidenceClaimKeepsItsGrade(t *testing.T) {
	// An evidence note claiming unmeasured performance is a control-plane
	// defect, not prose: its class is the proof failure, so no cap applies.
	f := Finding{
		Severity: "P1", Confidence: "high", Class: "false-green-proof", Title: "Latency claim has no measurement",
		File: "notes.md", Line: 2, Quote: "the count is 7",
		Contract: "A performance claim needs a before and after.", Verification: "Read the note and the cited run.", Fix: "Measure it.",
	}
	got := proofCheck(Report{Verdict: "ok", Findings: []Finding{f}}, nil)
	if c := got.Counts(); c.P1 != 1 {
		t.Fatalf("counts = %+v, want the evidence-claim finding to stay P1", c)
	}
}
