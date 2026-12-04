package packet

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/linuxdynasty/reviewd/internal/findings"
	"github.com/linuxdynasty/reviewd/internal/github"
)

// hatchKind groups the escape hatches reviewd looks for.
type hatchKind string

const (
	lintSuppression  hatchKind = "lint-suppression"
	linterConfig     hatchKind = "linter-config"
	ciWeakening      hatchKind = "ci-weakening"
	timingWorkaround hatchKind = "timing-workaround"
	newMarkdown      hatchKind = "new-markdown"
)

// hatchKinds is every kind, in the order the packet lists them.
var hatchKinds = []hatchKind{lintSuppression, linterConfig, ciWeakening, timingWorkaround, newMarkdown}

// hatch is one place the change adds a possible escape hatch.
type hatch struct {
	Kind hatchKind
	File string
	// Line is the line number in the file at the reviewed commit.
	Line int
	// Text is a bounded excerpt of the added line. Like File, it is untrusted.
	Text string
}

// lineRules match the text of an added line. A line is reported once per kind.
// Every match of re contains one of needs, which is far cheaper to look for, so
// re runs only on the few lines that hold one.
var lineRules = []struct {
	kind  hatchKind
	needs []string
	re    *regexp.Regexp
}{
	{lintSuppression, []string{"nolint", "eslint-disable", "#nosec"},
		regexp.MustCompile(`//\s*nolint\b|eslint-disable|#nosec\b`)},
	{ciWeakening, []string{"continue-on-error", "t.Skip"},
		regexp.MustCompile(`\bcontinue-on-error\s*:\s*["']?(?i:true)\b|\bt\.Skip(?:f|Now)?\b`)},
	{timingWorkaround, []string{"time.Sleep", "setTimeout", "requestAnimationFrame", "requestIdleCallback"},
		regexp.MustCompile(`\b(?:time\.Sleep|setTimeout|requestAnimationFrame|requestIdleCallback)\b`)},
}

func containsAny(s string, subs []string) bool {
	return slices.ContainsFunc(subs, func(sub string) bool { return strings.Contains(s, sub) })
}

// scanEscapeHatches returns the escape hatches a change adds: matches on the
// added lines of diff, in diff order, then the new Markdown files in files. It
// never reads context or removed lines. The result depends only on the input.
func scanEscapeHatches(diff string, files []github.File) []hatch {
	var out []hatch
	for _, added := range findings.AddedLines(diff) {
		if isProse(added.File) {
			continue
		}
		// The diff is bytes from the author. excerpt cuts on character
		// boundaries, which only exist in valid UTF-8.
		text := strings.ToValidUTF8(added.Text, "\uFFFD")
		report := func(kind hatchKind, at int) {
			out = append(out, hatch{Kind: kind, File: added.File, Line: added.Line, Text: excerpt(text, at)})
		}
		if isLinterConfig(added.File) {
			if at, ok := configSetting(text); ok {
				report(linterConfig, at)
			}
		}
		for _, rule := range lineRules {
			if !containsAny(text, rule.needs) {
				continue
			}
			if m := rule.re.FindStringIndex(text); m != nil {
				report(rule.kind, m[0])
			}
		}
	}
	// The file list says which files are new. A diff rebuilt from per-file
	// patches does not, so the diff headers cannot be used for this.
	for _, f := range files {
		if (f.Status == "added" || f.Status == "copied") && isStandaloneMarkdown(f.Filename) {
			out = append(out, hatch{Kind: newMarkdown, File: f.Filename, Line: 1, Text: "new Markdown file"})
		}
	}
	return out
}

// isLinterConfig reports whether p is a golangci-lint or ESLint flat
// configuration file.
func isLinterConfig(p string) bool {
	switch base := path.Base(p); base {
	case ".golangci.yml", ".golangci.yaml", ".golangci.toml", ".golangci.json":
		return true
	default:
		return strings.HasPrefix(base, "eslint.config.")
	}
}

// configSetting reports whether a linter configuration line can change what is
// checked, and where on the line that setting starts. Whether it excludes
// something depends on the keys around it, which an added line alone does not
// show, so every setting is reported and the reviewer reads the file. Block
// comments closed at the start of the line are skipped; what is left is not a
// setting when it is blank, a comment, or only brackets.
func configSetting(line string) (at int, ok bool) {
	t := strings.TrimSpace(line)
	for strings.HasPrefix(t, "/*") {
		_, rest, closed := strings.Cut(t[2:], "*/")
		if !closed {
			return 0, false
		}
		t = strings.TrimSpace(rest)
	}
	for _, comment := range []string{"#", "//", "* ", "*/"} {
		if strings.HasPrefix(t, comment) {
			return 0, false
		}
	}
	if strings.Trim(t, "{}[](),; ") == "" {
		return 0, false
	}
	// t is what remains at the end of the line, less trailing space.
	return len(strings.TrimRightFunc(line, unicode.IsSpace)) - len(t), true
}

// isProse reports whether p is a prose format, where a mention of a
// suppression or a sleep suppresses and delays nothing.
func isProse(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".markdown", ".rst", ".adoc":
		return true
	}
	return false
}

// isStandaloneMarkdown reports whether p is a Markdown file that is not under
// a docs tree: a directory called docs or doc at any depth.
func isStandaloneMarkdown(p string) bool {
	if ext := strings.ToLower(path.Ext(p)); ext != ".md" && ext != ".markdown" {
		return false
	}
	dirs := strings.Split(strings.ToLower(path.Dir(p)), "/")
	return !slices.Contains(dirs, "docs") && !slices.Contains(dirs, "doc")
}

const (
	// maxExcerptBytes bounds how much of an added line the packet repeats.
	maxExcerptBytes = 200
	// leadBytes is how much of a long line is kept before the match.
	leadBytes = 60
)

// excerpt returns line, or a window of a long one that keeps the match at byte
// offset at in view, without splitting a character.
func excerpt(line string, at int) string {
	if len(line) <= maxExcerptBytes {
		return strings.TrimSpace(line)
	}
	from := max(at-leadBytes, 0)
	for from > 0 && !utf8.RuneStart(line[from]) {
		from--
	}
	to := min(from+maxExcerptBytes, len(line))
	for to < len(line) && !utf8.RuneStart(line[to]) {
		to--
	}
	out := strings.TrimSpace(line[from:to])
	if from > 0 {
		out = "..." + out
	}
	if to < len(line) {
		out += "..."
	}
	return out
}
