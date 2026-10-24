package findings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// MaxReportBytes bounds the engine output reviewd will parse.
const MaxReportBytes = 1 << 20

// Finding is one problem the reviewer claims to have found. Every field except
// Fix is required: a finding without a quote from the code and a note on how it
// was verified is an opinion, and Check rejects it.
type Finding struct {
	// Severity is P0, P1 or P2.
	Severity string `json:"severity"`
	// Confidence is high, medium or low.
	Confidence string `json:"confidence"`
	// Class names the failure class, for example false-green-proof.
	Class string `json:"class"`
	Title string `json:"title"`
	// File is a path relative to the repository root.
	File string `json:"file"`
	Line int    `json:"line"`
	// Quote is the code the finding is about, copied from File near Line.
	Quote string `json:"quote"`
	// Contract is the rule or behavior the code violates.
	Contract string `json:"contract"`
	// Verification says what the reviewer read or searched to confirm it.
	Verification string `json:"verification"`
	Fix          string `json:"fix"`
}

// Report is the complete engine output for one pull request.
type Report struct {
	// Verdict is a single line stating the outcome and what was proven.
	Verdict   string   `json:"verdict"`
	ProofTier string   `json:"proof_tier"`
	Summary   []string `json:"summary"`
	// NotChecked lists claims the reviewer could not verify and the proof each
	// would need.
	NotChecked []string  `json:"not_checked"`
	Findings   []Finding `json:"findings"`
}

// Parse decodes engine output strictly: one JSON object, no unknown fields, no
// trailing text, and a verdict.
func Parse(raw []byte) (Report, error) {
	if len(raw) > MaxReportBytes {
		return Report{}, fmt.Errorf("findings: report is %d bytes, limit %d", len(raw), MaxReportBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var r Report
	if err := dec.Decode(&r); err != nil {
		return Report{}, fmt.Errorf("findings: decode report: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Report{}, errors.New("findings: unexpected text after the report")
	}
	if r.Verdict == "" {
		return Report{}, errors.New("findings: report has no verdict")
	}
	return r, nil
}
