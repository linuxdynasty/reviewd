package packet

import (
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

func TestBuildWritesComputedProofRequirements(t *testing.T) {
	src := baseSource()
	src.files = []github.File{
		{Filename: "go/internal/storage/postgres/reducer_queue_claim.go", Status: "modified"},
		{Filename: "go/internal/storage/postgres/reducer_queue_claim_test.go", Status: "added"},
	}
	src.checks = []github.CheckRun{
		{Name: "go-race-complete", Status: "completed", Conclusion: "success"},
		{Name: "go-core-complete", Status: "completed", Conclusion: "success"},
	}
	p, dir := build(t, src)

	proof := read(t, dir, "proof.md")
	for _, want := range []string{"contention", "live-postgres", "flow-diagram", "go-race-complete", "reducer_queue_claim_test.go"} {
		if !strings.Contains(proof, want) {
			t.Errorf("proof.md missing %q:\n%s", want, proof)
		}
	}
	// The expected-vs-ran gap must be stated, not left for the reviewer to
	// infer from an absence in checks.md.
	if !strings.Contains(proof, "no CI check on this head matches") {
		t.Errorf("proof.md does not state the unmatched requirement:\n%s", proof)
	}
	if !strings.Contains(proof, "skipped") {
		t.Errorf("proof.md does not state that a skipped proof counts as missing:\n%s", proof)
	}
	ids := proofreq.IDs(p.ProofRequirements)
	found := false
	for _, id := range ids {
		if id == "contention" {
			found = true
		}
	}
	if !found {
		t.Errorf("Packet.ProofRequirements = %v, want contention included", ids)
	}
}

func TestBuildProofListsContractFiles(t *testing.T) {
	src := baseSource()
	src.files = []github.File{
		{Filename: "go/cmd/api/wiring_router.go", Status: "modified"},
	}
	_, dir := build(t, src)
	proof := read(t, dir, "proof.md")
	if !strings.Contains(proof, "Changed contract, golden, or snapshot files") {
		t.Errorf("proof.md has no contract files section:\n%s", proof)
	}
	if !strings.Contains(proof, "contract-golden") {
		t.Errorf("proof.md does not require contract proof for an API surface change:\n%s", proof)
	}
}

func TestBuildProofForDocsOnlyChange(t *testing.T) {
	src := baseSource()
	src.files = []github.File{{Filename: "docs/guide.md", Status: "modified"}}
	p, dir := build(t, src)
	if len(p.ProofRequirements) != 0 {
		t.Errorf("ProofRequirements = %v, want none for docs-only", p.ProofRequirements)
	}
	if proof := read(t, dir, "proof.md"); !strings.Contains(proof, "no surface that owes computed proof") {
		t.Errorf("proof.md does not say the change owes no computed proof:\n%s", proof)
	}
}
