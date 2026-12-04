package packet

import (
	"fmt"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// filenames returns the changed paths.
func filenames(files []github.File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Filename
	}
	return out
}

// renderProof states the proof reviewd computed for this change and, for
// each requirement, which CI checks on this head could evidence it. The
// expected-vs-ran gap is printed, not left to be inferred from an absence.
func renderProof(files []github.File, checks []github.CheckRun, reqs []proofreq.Requirement) string {
	names := filenames(files)
	var b strings.Builder
	b.WriteString("# Required proof for this change\n\n")
	if len(reqs) == 0 {
		b.WriteString("This change touches no surface that owes computed proof (for example, it is documentation only). Return an empty `proof` list.\n")
		return b.String()
	}
	b.WriteString("reviewd computed these requirements from the changed paths; you do not choose whether they apply. " +
		"Account for every requirement with one `proof` row: `satisfied` with the check or command and its result, " +
		"`missing`, or `skipped` when the proof exists but did not run (a credential- or DSN-gated test that skipped counts as skipped, never as passed). " +
		"Use `not_applicable` only with the reason the surface is not really touched. " +
		"A required proof that is missing or skipped on a surface this change touches is a finding under the severity rules, and this review cannot be an all-clear while one is undischarged.\n")
	for _, r := range reqs {
		fmt.Fprintf(&b, "\n## %s (%s)\n\n%s\n", r.ID, r.Tier, r.Why)
		if len(r.CheckPatterns) == 0 {
			b.WriteString("- CI check names cannot evidence this requirement; judge it from the diff and the changed files below.\n")
			continue
		}
		matched := matchingChecks(checks, r.CheckPatterns)
		if len(matched) == 0 {
			fmt.Fprintf(&b, "- Expected vs ran: no CI check on this head matches %s.\n", strings.Join(r.CheckPatterns, ", "))
			continue
		}
		b.WriteString("- CI checks on this head that may evidence it:")
		for _, c := range matched {
			result := c.Conclusion
			if c.Status != "completed" {
				result = "PENDING (" + c.Status + ")"
			}
			fmt.Fprintf(&b, " %s: %s;", c.Name, result)
		}
		b.WriteString("\n  A matching check name is a lead, not proof: confirm the changed code's tests were selected and not skipped.\n")
	}
	writeFileList(&b, "Changed test files", proofreq.TestFiles(names))
	writeFileList(&b, "Changed contract, golden, or snapshot files", proofreq.ContractFiles(names))
	writeFileList(&b, "Changed diagram or architecture files", proofreq.DiagramFiles(names))
	return b.String()
}

func writeFileList(b *strings.Builder, heading string, files []string) {
	fmt.Fprintf(b, "\n## %s\n\n", heading)
	if len(files) == 0 {
		b.WriteString("None.\n")
		return
	}
	for _, f := range files {
		fmt.Fprintf(b, "- `%s`\n", oneLine(f))
	}
}

func matchingChecks(checks []github.CheckRun, patterns []string) []github.CheckRun {
	var out []github.CheckRun
	for _, c := range checks {
		lower := strings.ToLower(c.Name)
		for _, p := range patterns {
			if strings.Contains(lower, p) {
				out = append(out, c)
				break
			}
		}
	}
	return out
}
