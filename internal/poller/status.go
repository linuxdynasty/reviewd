package poller

import (
	"context"
	"fmt"
	"strconv"

	"github.com/linuxdynasty/reviewd/internal/github"
)

// StatusPublisher publishes GitHub commit statuses for PR heads. *github.Client
// implements it.
type StatusPublisher interface {
	CreateCommitStatus(ctx context.Context, repo, sha string, status github.CommitStatus) error
}

func (p *Poller) statusContext() string {
	if p.StatusContext == "" {
		return "reviewd"
	}
	return p.StatusContext
}

// publishStatus publishes a commit status when Statuses is configured. A
// (state, description, targetURL) tuple that was the last one published for the
// head key is skipped so repeated wait cycles do not spam the GitHub statuses
// API. A failed publish is not remembered, so the next cycle that asks for it
// tries again. Errors are logged as warnings and never fail a review or block
// ledger writes.
func (p *Poller) publishStatus(ctx context.Context, repo, sha, key, state, desc, targetURL string) {
	if p.Statuses == nil {
		return
	}
	sig := state + "\x00" + desc + "\x00" + targetURL
	if p.statusPublished(key, sig) {
		return
	}
	err := p.Statuses.CreateCommitStatus(ctx, repo, sha, github.CommitStatus{
		State:       state,
		Context:     p.statusContext(),
		Description: desc,
		TargetURL:   targetURL,
	})
	if err != nil {
		p.log().Warn("publish commit status failed; continuing",
			"repo", repo, "sha", sha, "state", state, "context", p.statusContext(), "error", err)
		return
	}
	p.markStatus(key, sig)
}

func (p *Poller) statusPublished(key, sig string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastStatus[key] == sig
}

// markStatus remembers sig as the last status published for key.
func (p *Poller) markStatus(key, sig string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastStatus == nil {
		p.lastStatus = map[string]string{}
	}
	p.lastStatus[key] = sig
}

func (p *Poller) publishReviewOutcome(ctx context.Context, job Job, res Result) {
	key := headKey(job.Repo, job.PR)
	targetURL := reviewTargetURL(job.Repo, job.PR.Number, res.ReviewID)
	if res.Blocking {
		desc := fmt.Sprintf("blocking: P0=%d P1=%d", res.P0, res.P1)
		if res.RejectedBlocking > 0 {
			desc += fmt.Sprintf(" rejected_blocking=%d", res.RejectedBlocking)
		}
		p.publishStatus(ctx, job.Repo, job.PR.HeadSHA, key, "failure", desc, targetURL)
		return
	}
	desc := fmt.Sprintf("clean (0 P0, 0 P1, %d P2)", res.P2)
	if res.MissingProof > 0 {
		noun := "items"
		if res.MissingProof == 1 {
			noun = "item"
		}
		desc = fmt.Sprintf("code clean (0 P0, 0 P1, %d P2); %d proof %s not shown", res.P2, res.MissingProof, noun)
	}
	p.publishStatus(ctx, job.Repo, job.PR.HeadSHA, key, "success", desc, targetURL)
}

func reviewTargetURL(repo string, pr int, reviewID string) string {
	if _, err := strconv.ParseInt(reviewID, 10, 64); err != nil {
		return ""
	}
	return fmt.Sprintf("https://github.com/%s/pull/%d#pullrequestreview-%s", repo, pr, reviewID)
}
