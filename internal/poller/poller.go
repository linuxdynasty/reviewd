// Package poller runs the reviewd polling loop: list the open pull requests
// of every target repository, review each head commit that has not been
// reviewed yet, and record the result.
//
// Dispatch is serial and reviews run concurrently up to Poller.MaxConcurrent.
// A review is recorded only after the Reviewer reports success, so a failed or
// crashed review is retried on the next cycle. One failing repository, review, or engine panic never
// stops the rest of the cycle.
package poller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/linuxdynasty/reviewd/internal/engine"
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
	// Recorded is true when the ledger already has a row for this head, which
	// only a re-review of a reviewed head can see.
	Recorded bool
}

// Result is what a successful review reports back.
type Result struct {
	// ReviewID is the id of the posted GitHub review, or "unknown".
	ReviewID string
	// P0, P1 and P2 count the posted findings by severity.
	P0, P1, P2 int
	// MissingProof counts required proof tiers that were absent or unevidenced.
	MissingProof int
	// RejectedBlocking counts P0/P1 findings dropped by validation.
	RejectedBlocking int
	// Blocking is true when the review withholds the all-clear.
	Blocking bool
}

// Reviewer reviews one pull request head and posts the result. It returns an
// error if the review was not fully posted.
type Reviewer interface {
	Review(ctx context.Context, job Job) (Result, error)
}

// DefaultMaxAttempts is how many times a head is tried before the poller gives
// up on it until it changes.
const DefaultMaxAttempts = 3

// Poller polls repositories and dispatches reviews.
type Poller struct {
	Lister   PRLister
	Checks   CheckLister
	Statuses StatusPublisher
	Store    Store
	Reviewer Reviewer
	// Rereview reviews a head even if the ledger says it was reviewed. A head
	// the ledger has a row for keeps that row; a head with none gets one. It is
	// for a one-off run (reviewd once --rereview) that wants a fresh look at
	// every open pull request, such as after the method changed; a daemon never
	// sets it.
	Rereview bool
	// SkipDrafts leaves draft pull requests unreviewed.
	SkipDrafts bool
	// WaitForChecks defers reviewing a head while CI checks are pending on it.
	WaitForChecks bool
	// WaitForChecksTimeout bounds WaitForChecks per head (zero means 30m).
	WaitForChecksTimeout time.Duration
	// WaitForChecksIgnore skips pending CI check runs whose names match any
	// configured case-insensitive substring.
	WaitForChecksIgnore []string
	// StatusContext names the GitHub commit status context when Statuses is set.
	// Empty defaults to "reviewd".
	StatusContext string
	// Now returns the current time; nil uses time.Now.
	Now func() time.Time
	// MaxConcurrent caps how many reviews run at once. Zero or less means 1.
	MaxConcurrent int
	// MaxAttempts is how many failed reviews of one head are tolerated before
	// the poller stops retrying it, so a head the engine can never review does
	// not cost a full engine run every cycle. Zero means DefaultMaxAttempts.
	// The count lives in memory: a restart gives every head a fresh start.
	// Rate limits do not count.
	MaxAttempts int
	// OnCycle, if set, is called with the stats of each cycle that Run
	// completes. The daemon uses it to write its heartbeat.
	OnCycle func(Stats)
	// Log receives one line per decision. Nil uses slog.Default.
	Log *slog.Logger

	mu           sync.Mutex
	failures     map[string]int
	firstPending map[string]time.Time
	lastStatus   map[string]string
}

// Stats summarizes one polling cycle for the operator.
type Stats struct {
	Repos            int
	PRsSeen          int
	Reviewed         int
	AlreadyReviewed  int
	Drafts           int
	WaitingForChecks int
	// GivenUp counts heads skipped because they failed MaxAttempts times.
	GivenUp int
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

// cycle is the shared state of one polling cycle. Dispatch is serial but
// reviews run on worker goroutines, so every Stats update goes through mu.
type cycle struct {
	mu   sync.Mutex
	st   Stats
	seen map[string]bool
}

// markSeen records a head as handled this cycle and reports whether it already was.
func (c *cycle) markSeen(key string) (already bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	already = c.seen[key]
	c.seen[key] = true
	return already
}

func (c *cycle) update(f func(*Stats)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f(&c.st)
}

// stopping reports whether no further work should start: shutdown was
// requested or GitHub asked for a backoff.
func (c *cycle) stopping(ctx context.Context) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ctx.Err() != nil || c.st.Backoff > 0
}

// limit is the effective review concurrency; unset means serial.
func (p *Poller) limit() int {
	if p.MaxConcurrent < 1 {
		return 1
	}
	return p.MaxConcurrent
}

// PollOnce runs one cycle over repos and returns what happened. It returns
// only after every review it started has finished, so cycles never overlap.
func (p *Poller) PollOnce(ctx context.Context, repos []targets.Resolved) Stats {
	c := cycle{seen: map[string]bool{}}
	start := time.Now()
	slots := make(chan struct{}, p.limit())
	var wg sync.WaitGroup
	for _, r := range repos {
		if c.stopping(ctx) {
			break
		}
		c.update(func(s *Stats) { s.Repos++ })
		prs, err := p.Lister.ListOpenPRs(ctx, r.FullName)
		if err != nil {
			c.update(func(s *Stats) { s.RepoErrors++ })
			p.log().Error("list pull requests failed", "repo", r.FullName, "error", err)
			p.noteRateLimit(&c, err)
			continue
		}
		for _, pr := range prs {
			if c.stopping(ctx) {
				break
			}
			p.dispatch(ctx, r, pr, &c, slots, &wg)
		}
	}
	wg.Wait()
	st := c.st
	if st.RepoErrors == 0 && st.Backoff == 0 && ctx.Err() == nil {
		p.forgetUnseen(c.seen)
	}
	p.log().Info("poll cycle finished",
		"repos", st.Repos, "prs_seen", st.PRsSeen, "reviewed", st.Reviewed,
		"already_reviewed", st.AlreadyReviewed, "drafts", st.Drafts, "waiting_for_checks", st.WaitingForChecks,
		"failed", st.Failed, "given_up", st.GivenUp,
		"repo_errors", st.RepoErrors, "record_errors", st.RecordErrors,
		"max_concurrent", p.limit(), "backoff", st.Backoff.String(),
		"duration", time.Since(start).Round(time.Millisecond).String())
	return st
}

// dispatch decides whether a pull request needs a review and, if so, starts
// it on a worker once a concurrency slot is free. The ledger checks run here,
// on the dispatching goroutine, so workers only ever review and record.
func (p *Poller) dispatch(ctx context.Context, r targets.Resolved, pr github.PullRequest, c *cycle, slots chan struct{}, wg *sync.WaitGroup) {
	key := headKey(r.FullName, pr)
	if c.markSeen(key) {
		// Offset pagination can list one pull request twice in a cycle.
		return
	}
	c.update(func(s *Stats) { s.PRsSeen++ })
	if pr.Draft && p.SkipDrafts {
		c.update(func(s *Stats) { s.Drafts++ })
		return
	}
	done, err := p.Store.Reviewed(ctx, r.FullName, pr.Number, pr.HeadSHA)
	if err != nil {
		c.update(func(s *Stats) { s.Failed++ })
		p.log().Error("ledger lookup failed", "repo", r.FullName, "pr", pr.Number, "error", err)
		return
	}
	if done && !p.Rereview {
		c.update(func(s *Stats) { s.AlreadyReviewed++ })
		return
	}
	if n := p.failureCount(key); n >= p.maxAttempts() {
		c.update(func(s *Stats) { s.GivenUp++ })
		p.log().Warn("giving up on this head until it changes", "repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "failed_attempts", n)
		return
	}
	if p.WaitForChecks && p.Checks != nil && p.deferForPendingChecks(ctx, r.FullName, pr, key, c) {
		return
	}
	repush, err := p.Store.HasPriorReview(ctx, r.FullName, pr.Number)
	if err != nil {
		c.update(func(s *Stats) { s.Failed++ })
		p.log().Error("ledger lookup failed", "repo", r.FullName, "pr", pr.Number, "error", err)
		return
	}

	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return
	}
	// A running review may have hit a rate limit while this one waited.
	if c.stopping(ctx) {
		<-slots
		return
	}
	job := Job{Repo: r.FullName, PR: pr, Repush: repush, Engine: r.Engine, Model: r.Model, Recorded: done}
	wg.Add(1)
	go func() {
		defer wg.Done()
		// The slot is freed after the result, including any rate-limit
		// backoff, is recorded, so the dispatcher sees it before the next start.
		defer func() { <-slots }()
		p.review(ctx, job, c)
	}()
}

// review runs one dispatched review and records it on success.
func (p *Poller) review(ctx context.Context, job Job, c *cycle) {
	pr := job.PR
	key := headKey(job.Repo, pr)
	log := p.log().With("repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA, "repush", job.Repush, "engine", job.Engine)
	log.Info("dispatching review")
	p.publishStatus(ctx, job.Repo, pr.HeadSHA, key, "pending", "reviewing changes", "")
	began := time.Now()
	res, err := p.safeReview(ctx, job)
	if err != nil {
		c.update(func(s *Stats) { s.Failed++ })
		log.Error("review failed; not recorded, will retry", "error", err, "duration", time.Since(began).Round(time.Millisecond).String())
		if !p.noteRateLimit(c, err) {
			if n := p.noteFailure(key); n >= p.maxAttempts() {
				p.publishStatus(ctx, job.Repo, pr.HeadSHA, key, "error", fmt.Sprintf("reviewd gave up after %d failed attempts", n), "")
			}
		}
		return
	}
	p.publishReviewOutcome(ctx, job, res)
	if job.Recorded {
		// The head already has its row. Writing nothing keeps the first
		// review as the record and the daemon's skip of this head intact. A head
		// with no row falls through and gets one.
		c.update(func(s *Stats) { s.Reviewed++ })
		log.Info("re-review posted; ledger unchanged", "review_id", res.ReviewID, "p0", res.P0, "p1", res.P1, "p2", res.P2,
			"duration", time.Since(began).Round(time.Millisecond).String())
		return
	}
	err = p.Store.Record(ctx, ledger.Entry{
		Repo: job.Repo, PR: pr.Number, HeadSHA: pr.HeadSHA, ReviewID: res.ReviewID,
		Engine: job.Engine, P0: res.P0, P1: res.P1, P2: res.P2,
	})
	if err != nil {
		c.update(func(s *Stats) { s.RecordErrors++ })
		log.Error("review posted but ledger write failed; this head will be reviewed again",
			"review_id", res.ReviewID, "error", err)
		return
	}
	c.update(func(s *Stats) { s.Reviewed++ })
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

// noteRateLimit records a backoff if err is a rate limit — GitHub's, or the
// engine provider's (a quota or overload says nothing about the head, so it
// must not count toward giving up on it) — and reports whether it was one.
func (p *Poller) noteRateLimit(c *cycle, err error) bool {
	var rl *github.RateLimitError
	after, engineTransient := engine.IsTransient(err)
	switch {
	case errors.As(err, &rl):
		after = rl.RetryAfter
	case !engineTransient:
		return false
	}
	c.update(func(s *Stats) {
		if after > s.Backoff {
			s.Backoff = after
		}
	})
	return true
}

func headKey(repo string, pr github.PullRequest) string {
	return strings.ToLower(repo) + "#" + strconv.Itoa(pr.Number) + "@" + pr.HeadSHA
}

func (p *Poller) maxAttempts() int {
	if p.MaxAttempts < 1 {
		return DefaultMaxAttempts
	}
	return p.MaxAttempts
}

func (p *Poller) failureCount(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failures[key]
}

func (p *Poller) noteFailure(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failures == nil {
		p.failures = map[string]int{}
	}
	p.failures[key]++
	return p.failures[key]
}

// forgetUnseen drops failure counts for heads that are no longer open (closed,
// or replaced by a new push), which bounds the map. It is only called after a cycle that listed every
// repository, so an outage cannot erase the memory.
func (p *Poller) forgetUnseen(seen map[string]bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k := range p.failures {
		if !seen[k] {
			delete(p.failures, k)
		}
	}
	for k := range p.firstPending {
		if !seen[k] {
			delete(p.firstPending, k)
		}
	}
	for k := range p.lastStatus {
		if !seen[k] {
			delete(p.lastStatus, k)
		}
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
		st := p.PollOnce(ctx, current)
		if p.OnCycle != nil {
			p.OnCycle(st)
		}
		if st.Backoff > wait {
			wait = st.Backoff
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
