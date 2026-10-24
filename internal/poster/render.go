package poster

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

// MaxBodyChars keeps the review body, marker included, under GitHub's 65,536
// character limit.
const MaxBodyChars = 60000

// markerReserve is room kept in the body for the trailing marker.
const markerReserve = 128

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
	s = strings.Map(dropControl, s)
	s = redactSecrets(s)
	s = htmlOpen.ReplaceAllString(s, "&lt;$1")
	s = strings.ReplaceAll(s, "&#", "&amp;#") // a numeric entity could decode to "@"
	s = suggestionFence.ReplaceAllString(s, "$1$2 $3")
	s = strings.ReplaceAll(s, "](", "]"+zeroWidthSpace+"(") // no clickable links under the owner's name
	s = strings.ReplaceAll(s, "![", "!"+zeroWidthSpace+"[")
	return strings.ReplaceAll(s, "@", "@"+zeroWidthSpace)
}

// dropControl removes terminal control characters (escape sequences can write
// to a clipboard or spoof a link in a terminal) but keeps newlines and tabs.
func dropControl(r rune) rune {
	if r == '\n' || r == '\t' {
		return r
	}
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
		return -1
	}
	return r
}

// secretShapes match strings that look like credentials. They are redacted from
// anything posted: a reviewer that reads a hard-coded key should say where it
// is, not repeat it in public.
var secretShapes = regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|` +
	`-----BEGIN [A-Z ]*PRIVATE KEY-----|xox[baprs]-[A-Za-z0-9-]{10,}|sk-[A-Za-z0-9]{32,}`)

func redactSecrets(s string) string { return secretShapes.ReplaceAllString(s, "[redacted secret]") }

// suggestionFence matches a code fence that GitHub would turn into a "Commit
// suggestion" button.
var suggestionFence = regexp.MustCompile("(?m)^([ \t]*)(`{3,}|~{3,})[ \t]*(suggestion)")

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
		fmt.Fprintf(&b, " · `%s:%d`", clean(strings.NewReplacer("`", "'", "\n", " ", "\r", " ").Replace(f.File)), f.Line)
	}
	fmt.Fprintf(&b, "\n\n**%s**\n\n%s\n\n%s\n\nVerified: %s", clean(f.Title), clean(f.Contract), fence(redactSecrets(strings.Map(dropControl, f.Quote))), clean(f.Verification))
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
	// Every review states all four counts, zeros included: a missing line would
	// read as "not counted" and not as "none found".
	n := chk.Counts()
	fmt.Fprintf(&b, "\n**P0** %d · **P1** %d · **P2** %d · **P3** %d\n", n.P0, n.P1, n.P2, n.P3)
	if rep.ProofTier != "" {
		fmt.Fprintf(&b, "\nProof tier: %s\n", clean(rep.ProofTier))
	}
	if len(rep.Summary) > 0 {
		b.WriteString("\n")
		for _, s := range rep.Summary {
			fmt.Fprintf(&b, "- %s\n", clean(s))
		}
	}
	var graded, minor []findings.Finding
	for _, f := range loose {
		if f.Severity == "P3" {
			minor = append(minor, f)
		} else {
			graded = append(graded, f)
		}
	}
	if len(graded) > 0 {
		b.WriteString("\n### Findings without an inline comment\n")
		for _, f := range graded {
			b.WriteString("\n" + renderFinding(f, true) + "\n")
		}
	}
	if len(minor) > 0 {
		b.WriteString("\n### P3 (does not block)\n")
		for _, f := range minor {
			b.WriteString("\n" + renderFinding(f, true) + "\n")
		}
	}
	if len(rep.NotChecked) > 0 {
		b.WriteString("\n### NOT_CHECKED (could not do)\n\n")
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
