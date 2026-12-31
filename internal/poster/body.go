package poster

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

// Bounds on the parts of the review body that must survive truncation. The
// counts line, the could-not-do list, and the dropped-finding note are what keep
// a reader from taking a partial review for an all-clear, so they are rendered
// first with a fixed worst-case size, and the findings list shrinks to fit what
// is left.
const (
	// maxNotChecked is the most could-not-do entries the body lists.
	maxNotChecked = 30
	// maxNotCheckedBytes caps one could-not-do entry.
	maxNotCheckedBytes = 600
	// maxVerdictBytes caps the verdict line in the header.
	maxVerdictBytes = 2000
	// maxProofTierBytes caps the proof-tier line in the tail.
	maxProofTierBytes = 500
	// maxSummaryBytes caps all summary lines together.
	maxSummaryBytes = 8000
	// omittedNoteReserve is room kept for the note that counts left-out findings.
	omittedNoteReserve = 256
)

// truncateBytes shortens s to at most max bytes on a rune boundary, ending in an
// ellipsis when it cuts.
func truncateBytes(s string, max int) string {
	const ellipsis = "…"
	if len(s) <= max {
		return s
	}
	cut := max - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + ellipsis
}

// itemCount formats n as "1 item" or "N items".
func itemCount(n int) string {
	if n == 1 {
		return "1 item"
	}
	return fmt.Sprintf("%d items", n)
}

// renderHead renders the verdict and the four severity counts.
// Every review states all four counts, zeros included: a missing line would read
// as "not counted" and not as "none found".
func renderHead(rep findings.Report, n findings.Counts) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**\n", truncateBytes(clean(rep.Verdict), maxVerdictBytes))
	fmt.Fprintf(&b, "\n**P0** %d · **P1** %d · **P2** %d · **P3** %d\n", n.P0, n.P1, n.P2, n.P3)
	return b.String()
}

// renderSummary renders the summary lines that fit in maxSummaryBytes, whole
// lines only, and counts the ones it left out.
func renderSummary(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n")
	used := 0
	for i, s := range lines {
		line := fmt.Sprintf("- %s\n", clean(s))
		if used+len(line) > maxSummaryBytes {
			fmt.Fprintf(&b, "- _%d more summary lines not shown_\n", len(lines)-i)
			break
		}
		used += len(line)
		b.WriteString(line)
	}
	return b.String()
}

// renderTail renders missing proof (always open), collapsible proof-tier and
// could-not-do blocks, and the dropped-finding warning (always open). Its size
// has a hard ceiling (maxProofTierBytes, maxNotChecked entries of
// maxNotCheckedBytes each, and one short note), so the body can reserve it
// before placing any findings.
func renderTail(proofTier string, notChecked []string, chk findings.Checked) string {
	var b strings.Builder
	if len(chk.MissingProof) > 0 {
		b.WriteString("\n### Required proof not shown (does not block, not an all-clear)\n\n")
		for _, s := range chk.MissingProof {
			fmt.Fprintf(&b, "- %s\n", truncateBytes(clean(s), maxNotCheckedBytes))
		}
	}
	if proofTier != "" {
		fmt.Fprintf(&b, "\n<details>\n<summary>Proof tier</summary>\n\n%s\n\n</details>\n",
			truncateBytes(clean(proofTier), maxProofTierBytes))
	}
	if len(notChecked) > 0 {
		fmt.Fprintf(&b, "\n<details>\n<summary>NOT_CHECKED (could not do) — %s</summary>\n\n", itemCount(len(notChecked)))
		for i, s := range notChecked {
			if i == maxNotChecked {
				fmt.Fprintf(&b, "- _%d more not shown_\n", len(notChecked)-maxNotChecked)
				break
			}
			// Cut after redaction: a cut before it could leave a partial secret that
			// no longer matches a secret shape.
			fmt.Fprintf(&b, "- %s\n", truncateBytes(clean(s), maxNotCheckedBytes))
		}
		b.WriteString("\n</details>\n")
	}
	if n := len(chk.Rejected); n > 0 {
		noun, verb := "finding was", "its"
		if n > 1 {
			noun, verb = "findings were", "their"
		}
		fmt.Fprintf(&b, "\n_%d %s dropped because %s evidence did not check out._", n, noun, verb)
		if chk.RejectedBlocking() > 0 {
			b.WriteString(" _One or more claimed P0 or P1, so treat this review as not an all-clear._")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// findingBlock is one rendered finding and the section wrapper it sits under.
type findingBlock struct {
	heading string // written before the first block of a section
	footer  string // written after the last block of a section (e.g. closing </details>)
	text    string
}

// renderFindings renders loose findings in sections, whole findings only. When
// they do not fit in budget bytes it keeps the most severe first (ties keep
// their order), stops at the first finding that does not fit, and ends with a
// note that says how many were left out.
func renderFindings(loose []findings.Finding, budget int) string {
	var graded, minor []findings.Finding
	for _, f := range loose {
		if f.Severity == "P3" {
			minor = append(minor, f)
		} else {
			graded = append(graded, f)
		}
	}
	blocks := func(heading, footer string, fs []findings.Finding) []findingBlock {
		out := make([]findingBlock, len(fs))
		for i, f := range fs {
			out[i] = findingBlock{heading: heading, footer: footer, text: "\n" + renderFinding(f, true) + "\n"}
		}
		return out
	}
	const gradedHeading = "\n### Findings without an inline comment\n"
	minorHeading := fmt.Sprintf("\n<details>\n<summary>P3 (does not block) — %s</summary>\n", itemCount(len(minor)))
	const minorFooter = "\n</details>\n"

	all := append(blocks(gradedHeading, "", graded), blocks(minorHeading, minorFooter, minor)...)
	if fit(all, budget) == len(all) {
		return join(all)
	}
	// Overflow: the severe findings keep their place.
	sort.SliceStable(graded, func(i, j int) bool { return graded[i].Severity < graded[j].Severity })
	all = append(blocks(gradedHeading, "", graded), blocks(minorHeading, minorFooter, minor)...)

	kept := fit(all, budget-omittedNoteReserve)
	left := len(all) - kept
	noun := "finding was"
	if left > 1 {
		noun = "findings were"
	}
	return join(all[:kept]) + fmt.Sprintf("\n_%d %s left out to keep this review under GitHub's size limit; the counts above still include them._\n", left, noun)
}

// fit returns how many leading blocks join renders in at most budget bytes,
// always reserving space to close the active section's footer.
func fit(blocks []findingBlock, budget int) int {
	used, lastHead, lastFoot := 0, "", ""
	for i, blk := range blocks {
		extra := len(blk.text)
		if blk.heading != lastHead {
			extra += len(lastFoot) + len(blk.heading)
		}
		if used+extra+len(blk.footer) > budget {
			return i
		}
		used += extra
		lastHead, lastFoot = blk.heading, blk.footer
	}
	return len(blocks)
}

// join concatenates blocks, writing each section heading once before its first
// block and its footer once after its last block.
func join(blocks []findingBlock) string {
	var b strings.Builder
	lastHead, lastFoot := "", ""
	for _, blk := range blocks {
		if blk.heading != lastHead {
			b.WriteString(lastFoot)
			b.WriteString(blk.heading)
			lastHead, lastFoot = blk.heading, blk.footer
		}
		b.WriteString(blk.text)
	}
	b.WriteString(lastFoot)
	return b.String()
}

// renderBody builds the review body. loose are findings that have no inline
// comment: those outside the diff, plus inline ones when GitHub refused the
// line numbers.
//
// The body is laid out as header, summary, findings, missing proof, collapsible
// proof-tier and could-not-do blocks, and dropped-finding note. The header and
// tail are bounded and reserved first; only the findings list gives way when
// the body would pass the size limit.
func renderBody(rep findings.Report, loose []findings.Finding, chk findings.Checked) string {
	head := renderHead(rep, chk.Counts()) + renderSummary(rep.Summary)
	tail := renderTail(rep.ProofTier, rep.NotChecked, chk)
	budget := MaxBodyChars - markerReserve - len(head) - len(tail)
	return capBody(head + renderFindings(loose, budget) + tail)
}

// capBody truncates s to MaxBodyChars bytes on a rune boundary. renderBody
// bounds every part of the body already, so this is a last guard and not the
// way findings are trimmed.
func capBody(s string) string {
	const note = "\n\n_(truncated)_"
	limit := MaxBodyChars - markerReserve
	if len(s) <= limit {
		return s
	}
	cut := limit - len(note)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + note
}
