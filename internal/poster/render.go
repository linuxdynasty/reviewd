package poster

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

// MaxBodyChars keeps the review body, marker included, under GitHub's 65,536
// character limit.
const MaxBodyChars = 60000

// markerReserve is room kept in the body for the trailing marker.
const markerReserve = 128

const zeroWidthSpace = "\u200b"

// htmlOpen matches a "<" that could begin a tag, closing tag, comment,
// declaration, or processing instruction. A "<" followed by anything else, such
// as the comparison in "it < 0", cannot start markup and is left readable.
// Backtick code spans are not special-cased: an unmatched backtick would let an
// attacker decide which text the escaping skips.
var htmlOpen = regexp.MustCompile(`<([A-Za-z/!?])`)

// clean defuses engine text before it is posted under reviewd's name. The text
// derives from untrusted pull request content, so it must not notify people
// (@mentions), load remote images (a data-exfiltration channel), inject HTML,
// or turn into other text when GitHub renders it. An ampersand that starts an
// entity is escaped, so no entity, named or numeric, can decode to a character
// such as "@" or "_". A
// reference-style link ("[text][label]"), math ("$...$", or a fence labelled
// math) and a diagram fence are neutralized too, and a dollar sign is replaced
// by its fullwidth form, because no entity or escape stops GitHub reading it as
// the start of a formula: each shows different text than
// it contains, which would hide part of a secret from the guard while a reader
// still sees it. Prose carries no code fence at all; code goes in the quote.
func clean(s string) string {
	s = strings.Map(dropControl, s)
	s = redactSecrets(s)
	s = ampersandStart.ReplaceAllString(s, "&amp;$1") // before the "&lt;" below, which must stay
	s = htmlOpen.ReplaceAllString(s, "&lt;$1")
	s = fenceRun.ReplaceAllStringFunc(s, func(run string) string { return strings.Join(strings.Split(run, ""), zeroWidthSpace) })
	s = strings.ReplaceAll(s, "](", "]"+zeroWidthSpace+"(") // no clickable links under the owner's name
	s = strings.ReplaceAll(s, "][", "]"+zeroWidthSpace+"[")
	s = strings.ReplaceAll(s, "]:", "]"+zeroWidthSpace+":")
	s = strings.ReplaceAll(s, "$", fullwidthDollar) // GitHub decodes an entity before it looks for math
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
	if r >= 0xE0000 && r <= 0xE007F { // the tag block mirrors ASCII and is invisible in most renderers
		return -1
	}
	return r
}

// privateKeys and tokenShapes match strings that look like credentials. They
// are redacted from anything posted: a reviewer that reads a hard-coded key
// should say where it is, not repeat it in public.
//
// A private key is redacted as a whole PEM block, from the BEGIN line through
// the END line: matching only the header would post the base64 body. The first
// alternative takes a terminated block (non-greedy, so two blocks in one value
// stay two matches). The second takes an unterminated one from BEGIN to the end
// of that text value, because a missing END line must not leak the body.
var privateKeys = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY( BLOCK)?-----.*?-----END [A-Z ]*PRIVATE KEY( BLOCK)?-----|` +
	`-----BEGIN [A-Z ]*PRIVATE KEY( BLOCK)?-----.*`)

// tokenShapes match tokens. A token of open length can take the start of a token
// written right after it ("ghp" of "ghp_..."), which would leave the rest of
// that one unmatched, so such a match also takes every letter, digit and "_"
// that follows, and each single "-" before one. It stops at "--". An AWS key ID
// has a fixed length, but one written right before another can take that one's
// prefix, so its match also takes every capital letter and digit that follows.
var tokenShapes = regexp.MustCompile(`(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|` +
	`xox[baprs]-[A-Za-z0-9-]{10,}|sk-[A-Za-z0-9]{32,})(?:-?[A-Za-z0-9_])*|AKIA[0-9A-Z]{16,}`)

// slackShape is a Slack token, whose body may hold "--". It is matched on its
// own as well as in tokenShapes: a token before it can take its start and stop
// at its "--", which would leave its tail.
var slackShape = regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`)

const redactionNote = "[redacted secret]"

// redactSecrets replaces every credential shape in s. Private keys go first: a
// Slack token may hold "-", so matched on the same text it would take the dashes
// of a BEGIN line right after it and leave the key's body.
func redactSecrets(s string) string {
	return redactTokens(privateKeys.ReplaceAllString(s, redactionNote))
}

// redactTokens replaces each run of s that tokenShapes or slackShape match.
// Matches of the two that overlap are replaced by one note.
func redactTokens(s string) string {
	spans := append(tokenShapes.FindAllStringIndex(s, -1), slackShape.FindAllStringIndex(s, -1)...)
	slices.SortFunc(spans, func(a, b []int) int { return cmp.Compare(a[0], b[0]) })
	var out strings.Builder
	end := 0 // how much of s is written or redacted
	for _, span := range spans {
		if span[0] >= end {
			out.WriteString(s[end:span[0]])
			out.WriteString(redactionNote)
		}
		end = max(end, span[1])
	}
	out.WriteString(s[end:])
	return out.String()
}

// ampersandStart matches an ampersand that begins an entity: one followed by a
// letter or "#" (no entity name starts with a digit). Named references without a
// semicolon are decoded too, so the name is not required to end in one. Any other ampersand, as in "a && b",
// decodes to nothing and is left as written, which keeps code in a span readable.
var ampersandStart = regexp.MustCompile(`&([A-Za-z#])`)

// fullwidthDollar stands for a dollar sign. GitHub decodes an entity such as
// &#36; before it looks for math, so an entity still opens a formula whose text
// is not the text the guard saw. The fullwidth sign is not math, and NFKD folds
// it back to the ASCII sign, which squash drops.
var fullwidthDollar = string(rune(0xFF04))

// fenceRun matches three or more backticks or tildes anywhere in prose, which
// is how a fenced block starts at the front of a line, in a quote or in a list.
// GitHub renders fences labelled math, mermaid, geojson, topojson and stl as
// something other than the text they hold, and turns a suggestion fence into a
// "Commit suggestion" button. Breaking every run covers all of them.
var fenceRun = regexp.MustCompile("`{3,}|~{3,}")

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
	fmt.Fprintf(&b, "\n\n**%s**\n\n%s\n\n%s", clean(f.Title), clean(f.Contract), fence(redactSecrets(strings.Map(dropControl, f.Quote))))
	if strings.TrimSpace(f.Fix) != "" {
		fmt.Fprintf(&b, "\n\n**Suggested fix:** %s", clean(f.Fix))
	}
	fmt.Fprintf(&b, "\n\n_Verified: %s_", clean(f.Verification))
	return b.String()
}
