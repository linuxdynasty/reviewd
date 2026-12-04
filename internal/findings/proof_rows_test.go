package findings

import (
	"testing"

	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// TestEveryRequirementFitsInTheProofRowsRead keeps the custom-rule limits in
// proofreq inside what missingProof reads, so no requirement is ever left
// permanently missing by truncation.
func TestEveryRequirementFitsInTheProofRowsRead(t *testing.T) {
	if proofreq.MaxRequirements > maxProofRows {
		t.Errorf("proofreq allows %d requirements but only %d proof rows are read", proofreq.MaxRequirements, maxProofRows)
	}
}
