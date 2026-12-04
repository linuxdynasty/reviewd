package packet

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// ApplyProof recomputes the packet's proof requirements as the built-in ones
// plus each custom rule a changed file matches, and rewrites proof.md to
// match. sources are lines saying where the custom rules came from, or why
// some were not used. Custom rules only add requirements: every built-in one
// Build computed is kept. On an error, including ctx ending while rules are
// matched, the packet is left as it was.
func (p *Packet) ApplyProof(ctx context.Context, custom []proofreq.Custom, sources []string) error {
	reqs, err := proofreq.ForFilesWith(ctx, requirementPaths(p.files), custom)
	if err != nil {
		return fmt.Errorf("packet: %w", err)
	}
	previous, err := previousOnly(ctx, p.files, custom)
	if err != nil {
		return fmt.Errorf("packet: %w", err)
	}
	body := renderProof(proofInput{files: p.files, checks: p.checks, body: p.Pull.Body, reqs: reqs, sources: sources, previous: previous})
	if err := os.WriteFile(filepath.Join(p.Dir, "proof.md"), []byte(body), 0o600); err != nil {
		return fmt.Errorf("packet: %w", err)
	}
	p.ProofRequirements = reqs
	return nil
}

func writeSources(b *strings.Builder, sources []string) {
	if len(sources) == 0 {
		return
	}
	b.WriteString("## Proof rule sources\n\n")
	for _, s := range sources {
		fmt.Fprintf(b, "- %s\n", s)
	}
	b.WriteString("\n")
}

// sourceLine says where a custom requirement came from; built-ins say nothing.
func sourceLine(src proofreq.Source) string {
	switch src {
	case proofreq.SourceRepository:
		return "- Required by the repository's proof rules (the default base branch's `.reviewd.toml`).\n"
	case proofreq.SourceOperator:
		return "- Required by the reviewd operator's config for this repository.\n"
	}
	return ""
}

// writeArtifacts says, for each artifact the requirement expects, whether a
// CI check name or the pull request description suggests one exists. The
// description is untrusted, so only the fact that it mentions the artifact is
// written, never its text, and that mention is an author's claim, not proof.
func writeArtifacts(b *strings.Builder, checks []github.CheckRun, body string, kinds []string) {
	lowerBody := strings.ToLower(body)
	for _, kind := range kinds {
		keywords := proofreq.ArtifactKeywords(kind)
		fmt.Fprintf(b, "- Expected artifact `%s` (%s): ", kind, proofreq.ArtifactDescription(kind))
		var found []string
		if matched := matchingChecks(checks, keywords); len(matched) > 0 {
			names := make([]string, len(matched))
			for i, c := range matched {
				names[i] = quotedName(c.Name)
			}
			found = append(found, "CI checks that may carry it: "+strings.Join(names, ", "))
		}
		if containsAny(lowerBody, keywords) {
			found = append(found, "the pull request description mentions it, which is an author's claim: open the artifact before counting it")
		}
		if len(found) == 0 {
			b.WriteString("no CI check name and nothing in the pull request description suggests one. Treat it as missing unless you find it.\n")
			continue
		}
		b.WriteString(strings.Join(found, "; ") + ".\n")
	}
}
