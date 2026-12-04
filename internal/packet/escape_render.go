package packet

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/linuxdynasty/reviewd/internal/github"
)

const (
	// maxHatchesPerKind caps the entries listed for one kind, so a flood of
	// one kind cannot fill the engine's context or push out another kind.
	maxHatchesPerKind = 100
	// maxOmittedFiles caps how many files with unlisted entries are named.
	maxOmittedFiles = 20
)

const escapeIntro = "# Escape hatches added by this change\n\n" +
	"reviewd searched the lines this change adds for lint suppressions, linter configuration settings, " +
	"CI weakenings and skipped tests, and timing workarounds, and the file list for new Markdown files outside docs trees. " +
	"Each entry is a lead to audit, not a finding: read the code at that line and decide whether the change " +
	"gives a root-cause justification for it. Removed and unchanged lines are not listed, " +
	"Markdown, reStructuredText and AsciiDoc text is not searched, a file the diff shows as binary has no lines to search, " +
	"and a workaround spelled another way is not matched.\n"

// unpatched returns the files GitHub gave no patch for, when the diff had to be
// rebuilt from patches. Their added lines were never seen.
func unpatched(files []github.File, rebuilt bool) []string {
	if !rebuilt {
		return nil
	}
	var out []string
	for _, f := range files {
		if f.Patch == "" {
			out = append(out, f.Filename)
		}
	}
	return out
}

// renderEscapeHatches renders escape-hatches.md. unscanned names the files
// whose added lines were not searched, and partial says the diff was not whole.
// Paths and excerpts are the author's text: each is held to one line and all of
// them sit inside an untrusted fence.
func renderEscapeHatches(hatches []hatch, unscanned []string, partial bool) string {
	var b strings.Builder
	b.WriteString(escapeIntro)
	if partial {
		b.WriteString("\n**This scan was partial.** GitHub did not serve the whole diff, so only the per-file patches it gave " +
			"were searched. This list does not show the change is free of them.\n")
	}
	var body strings.Builder
	for _, kind := range hatchKinds {
		writeKind(&body, kind, hatches)
	}
	if len(unscanned) > 0 {
		body.WriteString("## Files not searched (no patch from GitHub)\n\n")
		for _, name := range unscanned[:min(len(unscanned), maxHatchesPerKind)] {
			fmt.Fprintf(&body, "- %s\n", safeName(name))
		}
		if n := len(unscanned) - maxHatchesPerKind; n > 0 {
			fmt.Fprintf(&body, "%d more files not named\n", n)
		}
	}
	if len(hatches) == 0 {
		b.WriteString("\nNo escape hatch matched in what was searched.\n")
	} else {
		fmt.Fprintf(&b, "\nEntries matched: %d, each as `file:line: added text`.\n", len(hatches))
	}
	if body.Len() > 0 {
		b.WriteString("\n" + untrustedNote + "\n")
		b.WriteString(fenced("UNTRUSTED DIFF TEXT", body.String()))
	}
	return b.String()
}

// writeKind lists the entries of one kind. Past the cap it counts what it left
// out and names the files, so the reviewer knows where else to look.
func writeKind(b *strings.Builder, kind hatchKind, hatches []hatch) {
	var of []hatch
	for _, h := range hatches {
		if h.Kind == kind {
			of = append(of, h)
		}
	}
	if len(of) == 0 {
		return
	}
	fmt.Fprintf(b, "## %s (%d)\n\n", kind, len(of))
	for _, h := range of[:min(len(of), maxHatchesPerKind)] {
		fmt.Fprintf(b, "- %s:%d: %s\n", safeName(h.File), h.Line, oneLine(strings.ReplaceAll(h.Text, "\t", " ")))
	}
	if len(of) > maxHatchesPerKind {
		writeOmitted(b, of[maxHatchesPerKind:])
	}
	b.WriteString("\n")
}

func writeOmitted(b *strings.Builder, omitted []hatch) {
	counts := map[string]int{}
	var order []string
	for _, h := range omitted {
		if counts[h.File] == 0 {
			order = append(order, h.File)
		}
		counts[h.File]++
	}
	fmt.Fprintf(b, "%d more not listed, in:\n", len(omitted))
	for _, name := range order[:min(len(order), maxOmittedFiles)] {
		fmt.Fprintf(b, "- %s: %d not listed\n", safeName(name), counts[name])
	}
	if n := len(order) - maxOmittedFiles; n > 0 {
		fmt.Fprintf(b, "and %d more files\n", n)
	}
}

// oneLine escapes every character that is not printable, so untrusted text
// cannot start a line of its own or reorder how one reads.
func oneLine(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
			continue
		}
		q := strconv.QuoteRuneToASCII(r)
		b.WriteString(q[1 : len(q)-1])
	}
	return b.String()
}
