package poster

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

// MaxBodyChars keeps the review body under GitHub's 65,536 character limit.
const MaxBodyChars = 60000

const zeroWidthSpace = "​"

// htmlOpen matches a "<" that could begin a tag, closing tag, comment,
// declaration, or processing instruction. A "<" followed by anything else, such
// as the comparison in "it < 0", cannot start markup and is left readable.
// Backtick code spans are not special-cased: an unmatched backtick would let an
// attacker decide which text the escaping skips.
var htmlOpen = regexp.MustCompile(`<([A-Za-z/!?])`)

// clean defuses engine text before it is posted under reviewd's name. The text
// derives from untrusted pull request content, so it must not notify people
// (@mentions), load remote images (a data-exfiltration channel), or inject
// HTML.
func clean(s string) string {
	s = htmlOpen.ReplaceAllString(s, "&lt;$1")
	s = strings.ReplaceAll(s, "![", "!"+zeroWidthSpace+"[")
	return strings.ReplaceAll(s, "@", "@"+zeroWidthSpace)
}

// fence wraps code in a Markdown fence longer than any backtick run inside it,
// so the quote cannot close the fence and write Markdown outside it.
func fence(code string) string {
	longest, run := 0, 0
	for _, r := range code {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	f := strings.Repeat("`", max(3, longest+1))
	return f + "\n" + strings.TrimRight(code, "\n") + "\n" + f
}

// renderFinding renders one finding. withLocation adds file:line for findings that
// are not attached to a line of the diff.
func renderFinding(f findings.Finding, withLocation bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** · %s · %s confidence", f.Severity, clean(f.Class), f.Confidence)
	if withLocation {
		fmt.Fprintf(&b, " · `%s:%d`", strings.ReplaceAll(f.File, "`", "'"), f.Line)
	}
	fmt.Fprintf(&b, "\n\n**%s**\n\n%s\n\n%s\n\nVerified: %s", clean(f.Title), clean(f.Contract), fence(f.Quote), clean(f.Verification))
	if strings.TrimSpace(f.Fix) != "" {
		fmt.Fprintf(&b, "\n\nFix: %s", clean(f.Fix))
	}
	return b.String()
}

// renderBody builds the review body. loose are findings that have no inline
// comment: those outside the diff, plus inline ones when GitHub refused the
// line numbers.
func renderBody(rep findings.Report, loose []findings.Finding, chk findings.Checked) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**\n", clean(rep.Verdict))
	if rep.ProofTier != "" {
		fmt.Fprintf(&b, "\nProof tier: %s\n", clean(rep.ProofTier))
	}
	if len(rep.Summary) > 0 {
		b.WriteString("\n")
		for _, s := range rep.Summary {
			fmt.Fprintf(&b, "- %s\n", clean(s))
		}
	}
	if len(loose) > 0 {
		b.WriteString("\n### Findings without an inline comment\n")
		for _, f := range loose {
			b.WriteString("\n" + renderFinding(f, true) + "\n")
		}
	}
	if len(rep.NotChecked) > 0 {
		b.WriteString("\n### NOT_CHECKED\n\n")
		for _, s := range rep.NotChecked {
			fmt.Fprintf(&b, "- %s\n", clean(s))
		}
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
	return capBody(b.String())
}

// capBody truncates s to MaxBodyChars bytes on a rune boundary.
func capBody(s string) string {
	const note = "\n\n_(truncated)_"
	if len(s) <= MaxBodyChars {
		return s
	}
	cut := MaxBodyChars - len(note)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + note
}
