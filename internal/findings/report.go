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

// ProofRow is the reviewer's account of one proof requirement that reviewd
// computed for this change (see packet/proof.md). Status is "satisfied"
// (the proof ran, or the artifact is present), "missing", "skipped" (it
// exists but did not run, for example a credential- or DSN-gated live test),
// or "not_applicable". Evidence names what backs the status: the CI check and
// its result, the command and its outcome, the artifact, or the reason the
// requirement does not apply.
type ProofRow struct {
	Requirement string `json:"requirement"`
	Status      string `json:"status"`
	Evidence    string `json:"evidence"`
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
	// Proof accounts for every proof requirement reviewd computed for the
	// change. A required row that is absent, un-evidenced, missing, or
	// skipped leaves the review without an all-clear; see CheckWithProof.
	Proof []ProofRow `json:"proof"`
}

// maxReports bounds how many reports one engine output may hold.
const maxReports = 5

// Parse decodes engine output strictly and returns the report: see ParseAll.
func Parse(raw []byte) (Report, error) {
	r, _, err := ParseAll(raw)
	return r, err
}

// ParseAll decodes engine output strictly. The output is one report, or several
// complete reports separated only by white space, and the last is the result: a
// model that finishes a check after it has answered sends a revised report, and
// the revised one is its final answer. Every report must be a JSON object with
// no unknown fields and a verdict; any other text, before, between or after the
// reports, is an error. It also returns how many reports there were.
func ParseAll(raw []byte) (Report, int, error) {
	if len(raw) > MaxReportBytes {
		return Report{}, 0, fmt.Errorf("findings: report is %d bytes, limit %d", len(raw), MaxReportBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var last Report
	n := 0
	for {
		var r Report
		err := dec.Decode(&r)
		if errors.Is(err, io.EOF) && n > 0 {
			return last, n, nil
		}
		if err != nil {
			if n == 0 {
				return Report{}, 0, fmt.Errorf("findings: decode report: %w", err)
			}
			return Report{}, 0, errors.New("findings: unexpected text after the report")
		}
		if r.Verdict == "" {
			return Report{}, 0, errors.New("findings: report has no verdict")
		}
		if n++; n > maxReports {
			return Report{}, 0, fmt.Errorf("findings: more than %d reports", maxReports)
		}
		last = r
	}
}
