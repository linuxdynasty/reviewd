package packet

import (
	"fmt"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// filenames returns the changed paths as they are named at the head.
func filenames(files []github.File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Filename
	}
	return out
}

// assumedLine marks a requirement applied because its rule could not be
// matched, so the reviewer does not waive it for want of a matching file.
const assumedLine = "- Required without a match: reviewd could not match this rule's paths within its work limit for this change, so the requirement applies. " +
	"That no listed file visibly matches is not a reason to answer `not_applicable`.\n"

// proofInput is what proof.md is rendered from.
type proofInput struct {
	files  []github.File
	checks []github.CheckRun
	// body is the pull request description. It is untrusted: proof.md says
	// only whether it mentions an expected artifact, never what it says.
	body string
	reqs []proofreq.Requirement
	// verified holds, by requirement id, the passing checks that already
	// prove it.
	verified map[string][]string
	// sources says where custom proof rules came from, or why they did not.
	sources []string
	// previous holds, by requirement id, the renames that matched it only by
	// their previous path.
	previous map[string][]github.File
}

// renderProof states the proof reviewd computed for this change and, for
// each requirement, which CI checks on this head could evidence it. The
// expected-vs-ran gap is printed, not left to be inferred from an absence.
func renderProof(in proofInput) string {
	names := filenames(in.files)
	var b strings.Builder
	b.WriteString("# Required proof for this change\n\n")
	writeSources(&b, in.sources)
	if len(in.reqs) == 0 {
		b.WriteString("This change touches no surface that owes computed proof (for example, it is documentation only). Return an empty `proof` list.\n")
		return b.String()
	}
	b.WriteString("reviewd computed these requirements from the changed paths; you do not choose whether they apply. " +
		"Account for every requirement with one `proof` row: `satisfied` with the check or command and its result, " +
		"`missing`, or `skipped` when the proof exists but did not run (a credential- or DSN-gated test that skipped counts as skipped, never as passed). " +
		"Use `not_applicable` only with the reason the surface is not really touched. " +
		"Report a missing or skipped requirement honestly in its `proof` row (this review cannot be an all-clear while one is undischarged); " +
		"raise a blocking finding only for an actual code or test defect, not solely because CI is pending or this workspace could not run the proof.\n")
	for _, r := range in.reqs {
		fmt.Fprintf(&b, "\n## %s (%s)\n\n%s\n", r.ID, r.Tier, r.Why)
		if origin := sourceLine(r.Source); origin != "" {
			b.WriteString(origin)
		}
		if r.Assumed {
			b.WriteString(assumedLine)
		}
		writePreviousOnly(&b, in.previous[r.ID])
		if names := in.verified[r.ID]; len(names) > 0 {
			writeProved(&b, names)
			continue
		}
		writeCheckEvidence(&b, in.checks, r.CheckPatterns)
		writeArtifacts(&b, in.checks, in.body, r.Artifacts)
	}
	writeFileList(&b, "Changed test files", proofreq.TestFiles(names))
	writeFileList(&b, "Changed contract, golden, or snapshot files", proofreq.ContractFiles(names))
	writeFileList(&b, "Changed diagram or architecture files", proofreq.DiagramFiles(names))
	return b.String()
}

// maxProvedNames caps how many passing checks proof.md names per requirement.
const maxProvedNames = 5

// writeProved says CI already settled the requirement, so the engine does not
// grade it missing merely because it cannot run the tests itself.
func writeProved(b *strings.Builder, names []string) {
	shown := make([]string, 0, maxProvedNames)
	for _, n := range names[:min(len(names), maxProvedNames)] {
		shown = append(shown, quotedName(n)+": success")
	}
	fmt.Fprintf(b, "- **Proved by CI.** %d matching check(s) passed and none failed or is pending, including %s.\n"+
		"  Answer `satisfied` and cite them. Not being able to run the tests or read the CI logs here is not a gap, and is not a finding. "+
		"Report one only if you can quote workflow or test code showing these checks do not run the changed code's tests.\n",
		len(names), strings.Join(shown, "; "))
}

// ciVerified is the proof passing checks already settle. A fork gets none, nor
// does a change to the repository's own workflows or actions: either way the
// author controls what the checks run.
func ciVerified(reqs []proofreq.Requirement, files []github.File, checks []github.CheckRun, fork bool) map[string][]string {
	if fork || changesCI(files) {
		return nil
	}
	runs := make([]proofreq.Check, len(checks))
	for i, c := range checks {
		runs[i] = proofreq.Check(c)
	}
	return proofreq.CIVerified(reqs, runs)
}

// changesCI reports whether files touch the workflows or actions that decide
// what CI runs, under either name of a renamed file.
func changesCI(files []github.File) bool {
	for _, f := range files {
		for _, name := range []string{f.Filename, f.PreviousFilename} {
			if strings.HasPrefix(name, ".github/workflows/") || strings.HasPrefix(name, ".github/actions/") {
				return true
			}
		}
	}
	return false
}

func writeCheckEvidence(b *strings.Builder, checks []github.CheckRun, patterns []string) {
	if len(patterns) == 0 {
		b.WriteString("- CI check names cannot evidence this requirement; judge it from the diff and the changed files below.\n")
		return
	}
	matched := matchingChecks(checks, patterns)
	if len(matched) == 0 {
		fmt.Fprintf(b, "- Expected vs ran: no CI check on this head matches %s.\n", strings.Join(patterns, ", "))
		return
	}
	b.WriteString("- CI checks on this head that may evidence it:")
	for _, c := range matched {
		result := c.Conclusion
		if c.Status != "completed" {
			result = "PENDING (" + c.Status + ")"
		}
		fmt.Fprintf(b, " %s: %s;", quotedName(c.Name), result)
	}
	b.WriteString("\n  A matching check name is a lead, not proof: confirm the changed code's tests were selected and not skipped.\n")
}

func writeFileList(b *strings.Builder, heading string, files []string) {
	fmt.Fprintf(b, "\n## %s\n\n", heading)
	if len(files) == 0 {
		b.WriteString("None.\n")
		return
	}
	for _, f := range files {
		fmt.Fprintf(b, "- `%s`\n", safeName(f))
	}
}

func matchingChecks(checks []github.CheckRun, patterns []string) []github.CheckRun {
	var out []github.CheckRun
	for _, c := range checks {
		if proofreq.MatchesPattern(c.Name, patterns) {
			out = append(out, c)
		}
	}
	return out
}
