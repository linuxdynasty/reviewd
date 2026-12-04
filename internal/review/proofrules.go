package review

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/packet"
	"github.com/linuxdynasty/reviewd/internal/poller"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
	"github.com/linuxdynasty/reviewd/internal/workspace"
)

// maxProofConfigError bounds how much of a rejected .reviewd.toml's error is
// repeated in the posted review.
const maxProofConfigError = 400

// applyProofRules adds the operator's proof rules for this repository and,
// when the base is the default branch, the rules in the base commit's
// .reviewd.toml, then rewrites the packet's proof.md and requirements.
//
// The repository file is read from git's object store at the base commit,
// never from the pull request's checkout, so an author cannot change what
// their own change must prove. An unusable or invalid file is rejected whole
// and said so in the review: its rules do not apply, the built-in and operator
// requirements still do, and nothing narrows or widens without a note. A
// failure to read the base at all is returned so the poller retries.
func (r *Reviewer) applyProofRules(ctx context.Context, co Checkout, job poller.Job, pk *packet.Packet, baseTrusted bool) (notes []string, err error) {
	operator, err := proofreq.Compile(job.ProofRules, proofreq.SourceOperator)
	if err != nil {
		// Config loading validated these, so this is a programming error.
		return nil, fmt.Errorf("review: operator proof rules: %w", err)
	}
	var repo []proofreq.Custom
	var sources []string
	if !baseTrusted {
		sources = append(sources, fmt.Sprintf("The repository's `%s` was not read: the pull request's base branch is not the default branch, so its contents are unreviewed.", proofreq.RepoFile))
	} else {
		body, found, err := co.ReadBaseFile(ctx, pk.Pull.BaseSHA, proofreq.RepoFile, proofreq.MaxRepoFileBytes)
		var rejected error
		switch {
		case errors.Is(err, workspace.ErrUnusableBaseFile):
			rejected = err
		case err != nil:
			return nil, err
		case found:
			repo, rejected = proofreq.ParseRepoFile([]byte(body))
		}
		switch {
		case rejected != nil:
			// A TOML error can quote several lines; keep the note on one line.
			msg := boundedText(strings.Join(strings.Fields(rejected.Error()), " "), maxProofConfigError)
			r.log().Warn("repository proof config rejected; its rules were not applied",
				"repo", job.Repo, "pr", job.PR.Number, "base_sha", pk.Pull.BaseSHA, "file", proofreq.RepoFile, "error", msg)
			sources = append(sources, fmt.Sprintf("The default branch's `%s` was rejected, so none of its rules apply: %s", proofreq.RepoFile, msg))
			notes = append(notes, fmt.Sprintf("The default branch's %s was not applied, so the repository's custom proof rules were not required for this review (built-in proof requirements still were): %s", proofreq.RepoFile, msg))
			repo = nil
		case !found:
			sources = append(sources, fmt.Sprintf("The default branch has no `%s`; only built-in and operator rules apply.", proofreq.RepoFile))
		default:
			sources = append(sources, fmt.Sprintf("Loaded %d rule(s) from the default branch's `%s` at base commit %s.", len(repo), proofreq.RepoFile, pk.Pull.BaseSHA))
		}
	}
	merged, replaced := proofreq.Merge(repo, operator)
	if len(operator) > 0 {
		sources = append(sources, fmt.Sprintf("Loaded %d rule(s) from the reviewd operator's config.", len(operator)))
	}
	if len(replaced) > 0 {
		sources = append(sources, "The operator's config replaces these repository rules with its own: "+strings.Join(replaced, ", ")+".")
	}
	if err := pk.ApplyProof(ctx, merged, sources); err != nil {
		return nil, err
	}
	var assumed []string
	for _, req := range pk.ProofRequirements {
		if req.Assumed {
			assumed = append(assumed, req.ID)
		}
	}
	if len(assumed) > 0 {
		r.log().Warn("proof rule matching reached its work limit; unmatched rules are required",
			"repo", job.Repo, "pr", job.PR.Number, "assumed", strings.Join(assumed, ","))
	}
	r.log().Info("proof requirements computed", "repo", job.Repo, "pr", job.PR.Number,
		"repository_rules", len(repo), "operator_rules", len(operator), "replaced", len(replaced),
		"required", strings.Join(proofreq.IDs(pk.ProofRequirements), ","))
	return notes, nil
}
