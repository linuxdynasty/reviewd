// Package poller runs the reviewd polling loop: list the open pull requests
// of every target repository, review each head commit that has not been
// reviewed yet, and record the result.
//
// Dispatch is serial and reviews run concurrently up to Poller.MaxConcurrent.
// When slots are scarce the daemon gives the next free one to the ready head
// that has waited longest, across repositories.
// A review is recorded only after the Reviewer reports success, so a failed or
// crashed review is retried on the next cycle. One failing repository, review, or engine panic never
// stops the rest of the cycle.
package poller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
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
	// Engine, Model, and ReasoningEffort select the reviewer engine settings
	// for this repository.
	Engine          string
	Model           string
	ReasoningEffort string
	// Recorded is true when the ledger already has a row for this head, which
	// only a re-review of a reviewed head can see.
	Recorded bool
	// Rereview is true when this job explicitly re-reviews an already-recorded
	// head (via --rereview or a maintainer /reviewd comment), so Reviewer skips
	// its SkipIfPosted short-circuit.
	Rereview bool
	// RetriggerCommentID is the maintainer /reviewd comment id that triggered a
	// re-review of an already-recorded head, or 0 otherwise. It is recorded in
	// trigger_approvals only after the re-review posts successfully.
	RetriggerCommentID int64
	// FinalAttempt is true when a failure on this attempt would reach
	// Poller.MaxAttempts and stop retries for this head.
	FinalAttempt bool
	// ProofRules are the operator's proof rules for this repository.
	ProofRules []proofreq.Rule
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
	// Findings are the accepted findings, to be recorded with the review.
	Findings []ledger.Finding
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
	Lister PRLister
	Checks CheckLister
	// Files lists PR changed files for proof-scoped CI waiting.
	Files FileLister
	// RepoProof reads base-branch .reviewd.toml rules for proof-scoped CI waiting.
	RepoProof RepoFileReader
	Workflows WorkflowChecker
	Comments  CommentLister
	Triggers  TriggerStore
	Statuses  StatusPublisher
	Store     Store
	Reviewer  Reviewer
	// BypassGate skips the auto_review_authors / external_pr_trigger gate for
	// explicit operator invocations such as dry runs, re-reviews, or --pr.
	BypassGate bool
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
	// configured case-insensitive exact name, " / " job suffix, or glob pattern.
	WaitForChecksIgnore []string
	// StatusContext names the GitHub commit status context when Statuses is set.
	// Empty defaults to "reviewd".
	StatusContext string
	// Now returns the current time; nil uses time.Now.
	Now func() time.Time
	// MaxConcurrent caps how many reviews run at once. Zero or less means 1.
	MaxConcurrent int
	// PollConcurrency caps how many repositories have their open pull requests
	// listed concurrently in a cycle. Zero or less means DefaultPollConcurrency.
	PollConcurrency int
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

	mu                 sync.Mutex
	failures           map[string]int
	firstPending       map[string]time.Time
	readySince         map[string]readyState
	lastStatus         map[string]string
	inFlight           map[string]*inFlightReview
	actionsWarned      map[string]bool
	filesWarned        map[string]bool
	proofCache         map[string]cachedProof
	repoProofCache     map[string]cachedRepoRules
	memApprovedHeads   map[string]bool
	memMaxTriggerID    map[string]int64
	lastRetriggerCheck map[string]time.Time
	retriggerAttemptID map[string]int64
}

// Stats summarizes one polling cycle for the operator.
type Stats struct {
	Repos            int
	PRsSeen          int
	Reviewed         int
	AlreadyReviewed  int
	Drafts           int
	WaitingForChecks int
	// AwaitingApproval counts open PR heads held because their author is not
	// in auto_review_authors and no maintainer trigger has arrived yet.
	AwaitingApproval int
	// Dispatched counts reviews started on worker goroutines in this cycle.
	Dispatched int
	// InFlight counts open PR heads skipped because a review is already running.
	InFlight int
	// Queued counts ready PR heads deferred because all concurrency slots were busy.
	Queued int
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

// outcomeSink receives review completion outcomes from worker goroutines.
// PollOnce uses the per-cycle struct directly (waiting on wg before reading it);
// Run uses an asyncRun buffer so long-running workers never touch a finished cycle.
type outcomeSink interface {
	noteReviewed()
	noteFailed()
	noteRecordError()
	noteBackoff(after time.Duration, now time.Time)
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
	ar   *asyncRun
	// ready collects the daemon cycle's ready heads; only the dispatching
	// goroutine touches it.
	ready []readyHead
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

func (c *cycle) noteReviewed()    { c.update(func(s *Stats) { s.Reviewed++ }) }
func (c *cycle) noteFailed()      { c.update(func(s *Stats) { s.Failed++ }) }
func (c *cycle) noteRecordError() { c.update(func(s *Stats) { s.RecordErrors++ }) }
func (c *cycle) noteBackoff(after time.Duration, _ time.Time) {
	c.update(func(s *Stats) {
		if after > s.Backoff {
			s.Backoff = after
		}
	})
}

// stopping reports whether no further work should start: shutdown was
// requested or GitHub/the engine asked for a backoff.
func (c *cycle) stopping(ctx context.Context) bool {
	c.mu.Lock()
	cycleBackoff := c.st.Backoff > 0
	ar := c.ar
	c.mu.Unlock()
	return ctx.Err() != nil || cycleBackoff || (ar != nil && ar.hasBackoff())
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
	p.pollRepos(ctx, repos, &c, slots, &wg, nil)
	wg.Wait()
	st := c.st
	if st.RepoErrors == 0 && st.Backoff == 0 && ctx.Err() == nil {
		p.forgetUnseen(c.seen)
	}
	p.logCycle(st, start)
	return st
}

func (p *Poller) logCycle(st Stats, start time.Time) {
	p.log().Info("poll cycle finished",
		"repos", st.Repos, "prs_seen", st.PRsSeen, "dispatched", st.Dispatched,
		"in_flight", st.InFlight, "queued", st.Queued, "reviewed", st.Reviewed,
		"already_reviewed", st.AlreadyReviewed, "drafts", st.Drafts,
		"waiting_for_checks", st.WaitingForChecks, "awaiting_approval", st.AwaitingApproval,
		"failed", st.Failed, "given_up", st.GivenUp,
		"repo_errors", st.RepoErrors, "record_errors", st.RecordErrors,
		"max_concurrent", p.limit(), "backoff", st.Backoff.String(),
		"duration", time.Since(start).Round(time.Millisecond).String())
}

// dispatch decides whether a pull request needs a review. The ledger checks run
// here, on the dispatching goroutine, so workers only ever review and record.
// When ar is nil it starts the review once a concurrency slot is free. When ar
// is non-nil (daemon mode) it only collects the head, and startReady fills the
// free slots after the walk without blocking.
func (p *Poller) dispatch(ctx context.Context, r targets.Resolved, pr github.PullRequest, c *cycle, slots chan struct{}, wg *sync.WaitGroup, ar *asyncRun) {
	key := headKey(r.FullName, pr)
	if c.markSeen(key) {
		// Offset pagination can list one pull request twice in a cycle.
		return
	}
	c.update(func(s *Stats) { s.PRsSeen++ })
	if p.isInFlight(key) {
		c.update(func(s *Stats) { s.InFlight++ })
		return
	}
	if pr.Draft && p.SkipDrafts {
		p.forgetReady(key)
		c.update(func(s *Stats) { s.Drafts++ })
		return
	}
	done, err := p.Store.Reviewed(ctx, r.FullName, pr.Number, pr.HeadSHA)
	if err != nil {
		c.update(func(s *Stats) { s.Failed++ })
		p.log().Error("ledger lookup failed", "repo", r.FullName, "pr", pr.Number, "error", err)
		return
	}
	var retriggerCommentID int64
	if done && !p.Rereview {
		id, ok := p.checkRetriggerComment(ctx, r, pr, key, c)
		if !ok {
			c.update(func(s *Stats) { s.AlreadyReviewed++ })
			return
		}
		retriggerCommentID = id
	}
	if n := p.failureCount(key); n >= p.maxAttempts() {
		c.update(func(s *Stats) { s.GivenUp++ })
		p.log().Warn("giving up on this head until it changes", "repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "failed_attempts", n)
		return
	}
	needWorkflowCheck := p.WaitForChecks || (r.AutoReviewGated && !p.BypassGate && r.ExternalPRTrigger == config.ExternalPRTriggerCIOrComment)
	if needWorkflowCheck && p.deferForWorkflowApproval(ctx, r.FullName, pr, key, c) {
		return
	}
	var deferredByGate, checksVerified bool
	if retriggerCommentID == 0 {
		deferredByGate, checksVerified = p.deferForExternalGate(ctx, r, pr, key, c)
		if deferredByGate {
			return
		}
	}
	if !checksVerified && p.WaitForChecks && p.Checks != nil && p.deferForPendingChecks(ctx, r, pr, key, c) {
		return
	}
	repush, err := p.Store.HasPriorReview(ctx, r.FullName, pr.Number)
	if err != nil {
		c.update(func(s *Stats) { s.Failed++ })
		p.log().Error("ledger lookup failed", "repo", r.FullName, "pr", pr.Number, "error", err)
		return
	}
	// The head is not in flight, so its failure count cannot change before the
	// daemon starts it after the walk.
	job := Job{
		Repo:               r.FullName,
		PR:                 pr,
		Repush:             repush,
		Engine:             r.Engine,
		Model:              r.Model,
		ReasoningEffort:    r.ReasoningEffort,
		Recorded:           done,
		Rereview:           p.Rereview || retriggerCommentID > 0,
		RetriggerCommentID: retriggerCommentID,
		FinalAttempt:       p.failureCount(key)+1 >= p.maxAttempts(),
		ProofRules:         r.ProofRules,
	}
	if ar != nil {
		c.ready = append(c.ready, readyHead{key: key, job: job, since: p.markReady(key, p.now())})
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
	p.start(ctx, readyHead{key: key, job: job}, c, c, slots, wg)
}

// review runs one dispatched review and records it on success. It reports
// whether the review failed on a rate limit.
func (p *Poller) review(parentCtx, reviewCtx context.Context, job Job, sink outcomeSink, entry *inFlightReview) (rateLimited bool) {
	pr := job.PR
	key := headKey(job.Repo, pr)
	log := p.log().With("repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA, "repush", job.Repush, "engine", job.Engine)
	if entry.isSuperseded() {
		log.Info("in-flight review cancelled by newer push", "duration", "0s")
		return false
	}
	log.Info("dispatching review")
	p.publishStatus(reviewCtx, job.Repo, pr.HeadSHA, key, "pending", "reviewing changes", "")
	began := time.Now()
	res, err := p.safeReview(reviewCtx, job)
	if err != nil {
		dur := time.Since(began).Round(time.Millisecond).String()
		if p.noteRateLimit(sink, err) {
			if entry.isSuperseded() {
				log.Info("in-flight review cancelled by newer push", "duration", dur)
				return true
			}
			sink.noteFailed()
			log.Error("review failed; not recorded, will retry", "error", err, "duration", dur)
			return true
		}
		if entry.isSuperseded() {
			log.Info("in-flight review cancelled by newer push", "duration", dur)
			return false
		}
		sink.noteFailed()
		log.Error("review failed; not recorded, will retry", "error", err, "duration", dur)
		if n := p.noteFailure(key); n >= p.maxAttempts() {
			p.publishStatus(parentCtx, job.Repo, pr.HeadSHA, key, "error", fmt.Sprintf("reviewd gave up after %d failed attempts", n), "")
		}
		return false
	}
	// If safeReview returned nil, the review was already posted to GitHub
	// before any repush cancellation took effect. Publish and record using
	// parentCtx so a late cancel on reviewCtx does not lose the ledger record.
	p.publishReviewOutcome(parentCtx, job, res)
	if job.Recorded {
		if job.RetriggerCommentID > 0 && !p.recordRetriggerCompletion(parentCtx, job, key, sink) {
			return false
		}
		// The head already has its row. Writing nothing keeps the first
		// review as the record and the daemon's skip of this head intact. A head
		// with no row falls through and gets one.
		sink.noteReviewed()
		log.Info("re-review posted; ledger unchanged", "review_id", res.ReviewID, "p0", res.P0, "p1", res.P1, "p2", res.P2,
			"duration", time.Since(began).Round(time.Millisecond).String())
		return false
	}
	err = p.Store.Record(parentCtx, ledger.Entry{
		Repo: job.Repo, PR: pr.Number, HeadSHA: pr.HeadSHA, ReviewID: res.ReviewID,
		Engine: job.Engine, P0: res.P0, P1: res.P1, P2: res.P2, Findings: res.Findings,
	})
	if err != nil {
		sink.noteRecordError()
		log.Error("review posted but ledger write failed; this head will be reviewed again",
			"review_id", res.ReviewID, "error", err)
		return false
	}
	sink.noteReviewed()
	log.Info("review recorded", "review_id", res.ReviewID, "p0", res.P0, "p1", res.P1, "p2", res.P2, "findings", len(res.Findings),
		"duration", time.Since(began).Round(time.Millisecond).String())
	return false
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
func (p *Poller) noteRateLimit(sink outcomeSink, err error) bool {
	var rl *github.RateLimitError
	after, engineTransient := engine.IsTransient(err)
	switch {
	case errors.As(err, &rl):
		after = rl.RetryAfter
	case !engineTransient:
		return false
	}
	sink.noteBackoff(after, p.now())
	return true
}
