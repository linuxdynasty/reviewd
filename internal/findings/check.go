package findings

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxFindings caps the findings posted for one pull request, keeping the
	// most severe, so a runaway engine cannot flood a review.
	MaxFindings = 40

	maxClassRunes = 100
	maxTitleRunes = 200
	maxFieldRunes = 2000
	// quoteWindow is how many lines either side of a finding's line the quote
	// may appear in.
	quoteWindow = 10
)

// Source gives read access to files as they are at the reviewed head.
// Implementations must serve only paths inside the checkout.
type Source interface {
	// Lines returns the lines of path, and false if it does not exist.
	Lines(path string) ([]string, bool)
}

// Rejection is a finding that failed validation and why.
type Rejection struct {
	Finding Finding
	Reason  string
}

// Checked is the outcome of validating a report.
type Checked struct {
	// Inline findings sit on a line in the diff and become inline comments.
	Inline []Finding
	// BodyOnly findings are evidenced but sit outside the diff, such as a
	// caller the change broke, so they go in the review body.
	BodyOnly []Finding
	Rejected []Rejection
	// MissingProof names the proof requirements (computed by reviewd, not
	// chosen by the engine) that the report did not discharge. A review
	// with any entry here is not an all-clear, whatever its counts say.
	MissingProof []string
	// UnaccountedProof lists the required proof requirement IDs (in required
	// order) that the engine omitted completely from Report.Proof. Every ID
	// here also has an entry in MissingProof so direct callers stay
	// fail-closed, while the reviewer can distinguish a formatting omission
	// from an explicitly reported missing or skipped proof tier.
	UnaccountedProof []string
}

// Counts is the number of accepted findings per severity. P3 findings are
// posted in the review body and never block.
type Counts struct{ P0, P1, P2, P3 int }

// Counts tallies the accepted findings.
func (c Checked) Counts() Counts {
	var n Counts
	for _, f := range append(append([]Finding(nil), c.Inline...), c.BodyOnly...) {
		switch f.Severity {
		case "P0":
			n.P0++
		case "P1":
			n.P1++
		case "P2":
			n.P2++
		case "P3":
			n.P3++
		}
	}
	return n
}

// RejectedBlocking counts rejected findings that claimed P0 or P1. Their
// evidence failed, but the concern may be real, so they must prevent an
// all-clear.
func (c Checked) RejectedBlocking() int {
	n := 0
	for _, r := range c.Rejected {
		if r.Finding.Severity == "P0" || r.Finding.Severity == "P1" {
			n++
		}
	}
	return n
}

// Check validates every finding against the pull request, with no proof
// requirements. A finding is accepted only if it is complete, its file is
// inside the checkout, and its quote really appears near its line; engine
// output is untrusted text.
func Check(r Report, diff DiffIndex, src Source) Checked {
	return CheckWithProof(r, diff, src, nil)
}

// CheckWithProof is Check plus the proof-requirement accounting: required
// lists the requirement ids reviewd computed for this change. Every one the
// report does not discharge with an evidenced proof row lands in
// Checked.MissingProof, and any requirement id omitted from Report.Proof
// also lands in Checked.UnaccountedProof in required order.
func CheckWithProof(r Report, diff DiffIndex, src Source, required []string) Checked {
	var out Checked
	out.MissingProof, out.UnaccountedProof = checkProof(r.Proof, required)
	type candidate struct {
		f      Finding
		inline bool
	}
	var kept []candidate
	seen := map[string]bool{}
	for _, f := range r.Findings {
		f = capMarkdownProse(f)
		if reason := invalid(f, src); reason != "" {
			out.Rejected = append(out.Rejected, Rejection{f, reason})
			continue
		}
		key := fmt.Sprintf("%s:%d:%s:%s", f.File, f.Line, f.Class, strings.ToLower(f.Title))
		if seen[key] {
			out.Rejected = append(out.Rejected, Rejection{f, "duplicate of an earlier finding"})
			continue
		}
		seen[key] = true
		// A P3 never becomes an inline comment: an open review thread can block a
		// merge, and a P3 never blocks.
		kept = append(kept, candidate{f, f.Severity != "P3" && diff.Has(f.File, f.Line)})
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].f.Severity < kept[j].f.Severity })
	for i, c := range kept {
		switch {
		case i >= MaxFindings:
			out.Rejected = append(out.Rejected, Rejection{c.f, fmt.Sprintf("more than %d findings; kept the most severe", MaxFindings)})
		case c.inline:
			out.Inline = append(out.Inline, c.f)
		default:
			out.BodyOnly = append(out.BodyOnly, c.f)
		}
	}
	return out
}

// invalid returns why f cannot be posted, or "" if it can.
func invalid(f Finding, src Source) string {
	switch f.Severity {
	case "P0", "P1", "P2", "P3":
	default:
		return fmt.Sprintf("severity %q is not P0, P1, P2 or P3", f.Severity)
	}
	switch f.Confidence {
	case "high", "medium", "low":
	default:
		return fmt.Sprintf("confidence %q is not high, medium or low", f.Confidence)
	}
	for _, c := range []struct {
		name, val string
		max       int
	}{
		{"class", f.Class, maxClassRunes},
		{"title", f.Title, maxTitleRunes},
		{"quote", f.Quote, maxFieldRunes},
		{"contract", f.Contract, maxFieldRunes},
		{"verification", f.Verification, maxFieldRunes},
		{"fix", f.Fix, maxFieldRunes},
	} {
		if c.name != "fix" && strings.TrimSpace(c.val) == "" {
			return c.name + " is required"
		}
		if utf8.RuneCountInString(c.val) > c.max {
			return c.name + " too long"
		}
	}
	if !safePath(f.File) {
		return fmt.Sprintf("file %q is not a relative path inside the repository", f.File)
	}
	if f.Line < 1 {
		return "line must be positive"
	}
	lines, ok := src.Lines(f.File)
	if !ok {
		return fmt.Sprintf("file %q not found at the reviewed commit", f.File)
	}
	if f.Line > len(lines) {
		return fmt.Sprintf("line %d is past the end of %s (%d lines)", f.Line, f.File, len(lines))
	}
	lo, hi := max(f.Line-quoteWindow, 1), min(f.Line+quoteWindow, len(lines))
	window := squash(strings.Join(lines[lo-1:hi], " "))
	if !strings.Contains(window, squash(f.Quote)) {
		return fmt.Sprintf("quote not found within %d lines of %s:%d", quoteWindow, f.File, f.Line)
	}
	return ""
}

// squash collapses runs of whitespace so a quote survives reflowing.
func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// safePath accepts only clean relative slash-separated paths with no control
// characters (a newline in a name could break out of the Markdown it is shown in).
// A leading slash
// or a doubled one yields an empty segment and is rejected with "..".
func safePath(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\") || strings.ContainsFunc(p, unicode.IsControl) {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." || part == "" {
			return false
		}
	}
	return true
}
