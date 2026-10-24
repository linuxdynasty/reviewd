// Package prompt assembles the instruction an engine receives for one review.
// The reviewer methodology lives in embedded Markdown modules, in the order
// they are applied; this package fills in the pull request, adds the
// repository's own rules, and adds a clause for re-pushes.
package prompt

import (
	"embed"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const (
	// MaxRuleBytes caps one repository rule file.
	MaxRuleBytes = 20000
	// MaxRulesTotalBytes caps all rule files together.
	MaxRulesTotalBytes = 60000

	learnModule  = "10-learn-the-repo.md"
	packetModule = "20-packet.md"
)

//go:embed modules/*.md
var modules embed.FS

// Rule is a repository rule file read from the base branch.
type Rule struct {
	Path string
	Body string
}

// Inputs describes the review to instruct.
type Inputs struct {
	Repo    string
	PR      int
	HeadSHA string
	// Repush is true when an earlier head of this pull request was reviewed.
	Repush bool
	// Rules are the repository's own rule files. They must come from the base
	// branch: files in the pull request's own checkout may have been rewritten
	// by the pull request.
	Rules []Rule
}

// Build returns the complete prompt.
func Build(in Inputs) (string, error) {
	entries, err := modules.ReadDir("modules")
	if err != nil {
		return "", fmt.Errorf("prompt: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)

	fill := strings.NewReplacer("{{REPO}}", in.Repo, "{{PR}}", strconv.Itoa(in.PR), "{{HEAD}}", in.HeadSHA)
	var parts []string
	for _, name := range names {
		b, err := modules.ReadFile("modules/" + name)
		if err != nil {
			return "", fmt.Errorf("prompt: %w", err)
		}
		parts = append(parts, strings.TrimSpace(fill.Replace(string(b))))
		switch name {
		case learnModule:
			// Rules are added after substitution so their text stays literal.
			parts = append(parts, renderRules(in.Rules))
		case packetModule:
			if in.Repush {
				parts = append(parts, repushClause)
			}
		}
	}
	return strings.Join(parts, "\n\n") + "\n", nil
}

const repushClause = "## This is a re-push\n\n" +
	"An earlier head of this pull request was already reviewed. Start with " +
	"`packet/prior-reviews.md`: for each earlier finding, read the code at this " +
	"commit and decide whether it was really fixed. Report an earlier finding that " +
	"is still present or only half fixed. Do not report one that is resolved. Then " +
	"review the whole change as usual, because the new commits may have introduced " +
	"new problems."

func renderRules(rules []Rule) string {
	if len(rules) == 0 {
		return "## Repository rules\n\nNo repository rules were provided. Rely on the files you find under `repo/` and on the guidance in this prompt."
	}
	var b strings.Builder
	b.WriteString("## Repository rules (from the base branch)\n\n" +
		"These rule files come from the base branch, so the pull request could not have edited them. " +
		"Follow them over the generic guidance in this prompt.\n")
	remaining := MaxRulesTotalBytes
	for _, r := range rules {
		if remaining <= 0 {
			b.WriteString("\n_(further rule files omitted: size limit)_\n")
			break
		}
		body, note := r.Body, ""
		limit := min(MaxRuleBytes, remaining)
		if len(body) > limit {
			body, note = strings.ToValidUTF8(body[:limit], ""), "\n_(truncated: size limit)_"
		}
		remaining -= len(body)
		fmt.Fprintf(&b, "\n### %s\n\n%s\n%s\n", r.Path, fence(body), note)
	}
	return strings.TrimSpace(b.String())
}

// fence wraps text in a Markdown fence longer than any backtick run inside it.
func fence(text string) string {
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	f := strings.Repeat("`", max(3, longest+1))
	return f + "\n" + strings.TrimRight(text, "\n") + "\n" + f
}
