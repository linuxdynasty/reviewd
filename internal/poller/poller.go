// Package poller runs the reviewd polling loop: list the open pull requests
// of every target repository, review each head commit that has not been
// reviewed yet, and record the result.
//
// The loop is deliberately serial and conservative. A review is recorded only
// after the Reviewer reports success, so a failed or crashed review is retried
// on the next cycle. One failing repository, review, or engine panic never
// stops the rest of the cycle.
package poller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

// PRLister lists the open pull requests of a repository.
type PRLister interface {
	ListOpenPRs(ctx context.Context, repo string) ([]github.PullRequest, error)
}

// Store is the review ledger. *ledger.Ledger implements it.
type Store interface {
	Reviewed(ctx context.Context, repo string, pr int, sha string) (bool, error)
	HasPriorReview(ctx context.Context, repo string, pr int) (bool, error)
	Record(ctx context.Context, e ledger.Entry) error
}

// Job is one review to perform.
type Job struct {
	// Repo is "owner/name".
	Repo string
	// PR is the pull request at the head commit to review.
	PR github.PullRequest
	// Repush is true when an earlier head commit of this PR was reviewed.
	Repush bool
	// Engine and Model select the reviewer engine for this repository.
	Engine string
	Model  string
}

// Result is what a successful review reports back.
type Result struct {
	// ReviewID is the id of the posted GitHub review, or "unknown".
	ReviewID string
	// P0, P1 and P2 count the posted findings by severity.
	P0, P1, P2 int
}

// Reviewer reviews one pull request head and posts the result. It returns an
// error if the review was not fully posted.
type Reviewer interface {
	Review(ctx context.Context, job Job) (Result, error)
}

// Poller polls repositories and dispatches reviews.
type Poller struct {
	Lister   PRLister
	Store    Store
	Reviewer Reviewer
	// SkipDrafts leaves draft pull requests unreviewed.
	SkipDrafts bool
	// Log receives one line per decision. Nil uses slog.Default.
	Log *slog.Logger
}

// Stats summarizes one polling cycle for the operator.
type Stats struct {
	Repos           int
	PRsSeen         int
	Reviewed        int
	AlreadyReviewed int
	Drafts          int
	// Failed counts reviews that did not complete and will be retried.
	Failed int
	// RepoErrors counts repositories whose PR list could not be fetched.
	RepoErrors int
	// RecordErrors counts reviews that were posted but could not be written
	// to the ledger. They will be reviewed again, so they need attention.
	RecordErrors int
	// Backoff is how long to wait before the next cycle after a rate limit.
	// Zero means no rate limit was hit.
	Backoff time.Duration
}

func (p *Poller) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

// PollOnce runs one cycle over repos and returns what happened.
func (p *Poller) PollOnce(ctx context.Context, repos []targets.Resolved) Stats {
	var st Stats
	start := time.Now()
	for _, r := range repos {
		if ctx.Err() != nil || st.Backoff > 0 {
			break
		}
		st.Repos++
		prs, err := p.Lister.ListOpenPRs(ctx, r.FullName)
		if err != nil {
			st.RepoErrors++
			p.log().Error("list pull requests failed", "repo", r.FullName, "error", err)
			p.noteRateLimit(&st, err)
			continue
		}
		for _, pr := range prs {
			if ctx.Err() != nil || st.Backoff > 0 {
				break
			}
			p.handle(ctx, r, pr, &st)
		}
	}
	p.log().Info("poll cycle finished",
		"repos", st.Repos, "prs_seen", st.PRsSeen, "reviewed", st.Reviewed,
		"already_reviewed", st.AlreadyReviewed, "drafts", st.Drafts, "failed", st.Failed,
		"repo_errors", st.RepoErrors, "record_errors", st.RecordErrors,
		"backoff", st.Backoff.String(), "duration", time.Since(start).Round(time.Millisecond).String())
	return st
}

func (p *Poller) handle(ctx context.Context, r targets.Resolved, pr github.PullRequest, st *Stats) {
	st.PRsSeen++
	if pr.Draft && p.SkipDrafts {
		st.Drafts++
		return
	}
	done, err := p.Store.Reviewed(ctx, r.FullName, pr.Number, pr.HeadSHA)
	if err != nil {
		st.Failed++
		p.log().Error("ledger lookup failed", "repo", r.FullName, "pr", pr.Number, "error", err)
		return
	}
	if done {
		st.AlreadyReviewed++
		return
	}
	repush, err := p.Store.HasPriorReview(ctx, r.FullName, pr.Number)
	if err != nil {
		st.Failed++
		p.log().Error("ledger lookup failed", "repo", r.FullName, "pr", pr.Number, "error", err)
		return
	}

	job := Job{Repo: r.FullName, PR: pr, Repush: repush, Engine: r.Engine, Model: r.Model}
	log := p.log().With("repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "repush", repush, "engine", r.Engine)
	log.Info("dispatching review")
	began := time.Now()
	res, err := p.safeReview(ctx, job)
	if err != nil {
		st.Failed++
		log.Error("review failed; not recorded, will retry", "error", err, "duration", time.Since(began).Round(time.Millisecond).String())
		p.noteRateLimit(st, err)
		return
	}
	err = p.Store.Record(ctx, ledger.Entry{
		Repo: r.FullName, PR: pr.Number, HeadSHA: pr.HeadSHA, ReviewID: res.ReviewID,
		Engine: r.Engine, P0: res.P0, P1: res.P1, P2: res.P2,
	})
	if err != nil {
		st.RecordErrors++
		log.Error("review posted but ledger write failed; this head will be reviewed again",
			"review_id", res.ReviewID, "error", err)
		return
	}
	st.Reviewed++
	log.Info("review recorded", "review_id", res.ReviewID, "p0", res.P0, "p1", res.P1, "p2", res.P2,
		"duration", time.Since(began).Round(time.Millisecond).String())
}

// safeReview runs the reviewer and turns a panic into an error, so a buggy
// engine adapter cannot take the daemon down.
func (p *Poller) safeReview(ctx context.Context, job Job) (res Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("reviewer panic: %v", r)
		}
	}()
	return p.Reviewer.Review(ctx, job)
}

func (p *Poller) noteRateLimit(st *Stats, err error) {
	var rl *github.RateLimitError
	if errors.As(err, &rl) && rl.RetryAfter > st.Backoff {
		st.Backoff = rl.RetryAfter
	}
}

// Run polls until ctx is cancelled. resolve produces the repositories to
// poll; it runs on the first cycle and then every refreshEvery cycles (at
// least every cycle if refreshEvery < 1). If a refresh fails and returns
// nothing, the previous list stays in use, so a GitHub outage does not stop
// reviews of known repositories. After a rate limit the loop waits for the
// longer of interval and the requested backoff.
func (p *Poller) Run(ctx context.Context, resolve func(context.Context) ([]targets.Resolved, error), interval time.Duration, refreshEvery int) {
	if refreshEvery < 1 {
		refreshEvery = 1
	}
	var current []targets.Resolved
	for cycle := 0; ctx.Err() == nil; cycle++ {
		if cycle%refreshEvery == 0 {
			fresh, err := resolve(ctx)
			if err != nil {
				p.log().Error("resolving targets failed", "error", err, "kept_previous", len(fresh) == 0, "known_repos", len(current))
			}
			if len(fresh) > 0 {
				current = fresh
			}
		}
		if ctx.Err() != nil {
			return
		}
		wait := interval
		if st := p.PollOnce(ctx, current); st.Backoff > wait {
			wait = st.Backoff
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
