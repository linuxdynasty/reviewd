package findings

import (
	"fmt"
	"strings"
)

// maxProofRows bounds how many proof rows are considered; reviewd computes
// the requirements itself and there are only a handful, so a longer list is
// the engine padding its answer.
const maxProofRows = 32

// checkProof returns, in required order, why each required proof row is not
// discharged, together with the subset of required ids that the engine omitted
// completely from rows. A row discharges its requirement only when it is
// present, its status is "satisfied" or "not_applicable", and it carries
// evidence: the check or command and its result, or the reason it does not
// apply. A skipped live test is a missing proof, not a passed one.
func checkProof(rows []ProofRow, required []string) (missing, unaccounted []string) {
	if len(rows) > maxProofRows {
		rows = rows[:maxProofRows]
	}
	byReq := make(map[string]ProofRow, len(rows))
	for _, r := range rows {
		if _, ok := byReq[r.Requirement]; !ok {
			byReq[r.Requirement] = r
		}
	}
	for _, id := range required {
		r, ok := byReq[id]
		switch {
		case !ok:
			missing = append(missing, fmt.Sprintf("%s: the review did not account for this required proof", id))
			unaccounted = append(unaccounted, id)
		case r.Status != "satisfied" && r.Status != "not_applicable":
			missing = append(missing, fmt.Sprintf("%s: required proof is %s", id, statusName(r.Status)))
		case strings.TrimSpace(r.Evidence) == "":
			missing = append(missing, fmt.Sprintf("%s: proof row claims %q with no evidence", id, r.Status))
		}
	}
	return missing, unaccounted
}

func statusName(s string) string {
	if s == "" {
		return "unreported"
	}
	return s
}

// proseClasses are finding classes whose subject is the prose itself. A
// finding in one of these classes anchored on a Markdown file cannot block:
// severity follows the subject, and prose that nobody acts on as a contract,
// a measurement, or an instruction is a P3 at worst. A Markdown-anchored
// finding in any other class (for example false-green-proof about an
// evidence note's unmeasured claim) keeps its grade.
var proseClasses = map[string]bool{
	"documentation-drift": true,
	"documentation":       true,
	"wording":             true,
	"typo":                true,
	"formatting":          true,
}

// proofGapClasses are the classes of a finding that says only that proof was
// not shown or CI is still pending. Such a finding describes the evidence or
// CI timing, not a defect in the code, so it never blocks. Code-defect classes
// such as false-green-proof and evidence-overclaim keep their graded severity.
var proofGapClasses = map[string]bool{
	"runtime-proof-gap":     true,
	"missing-proof":         true,
	"proof-gap":             true,
	"unverified-proof":      true,
	"unrun-proof":           true,
	"missing-live-proof":    true,
	"missing-runtime-proof": true,
	"untested-proof":        true,
	"pending-ci":            true,
	"pending-proof":         true,
}

// capMarkdownProse downgrades a prose finding on a Markdown file to P3, and a
// proof-gap finding anywhere to P3. A P3 never blocks and never becomes an
// inline comment, so a proof gap cannot open a review thread that holds a
// merge. A proof tier the change does not meet is still reported, in the
// review body.
func capMarkdownProse(f Finding) Finding {
	lower := strings.ToLower(f.File)
	class := strings.ToLower(f.Class)
	if (strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown")) && proseClasses[class] {
		f.Severity = "P3"
	}
	if proofGapClasses[class] {
		f.Severity = "P3"
	}
	return f
}
