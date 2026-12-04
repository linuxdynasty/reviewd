package poller

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
)

// The daemon does not give a head a slot as it walks the repositories, because
// whichever head is listed first would win every freed slot. The walk collects
// the ready heads, and startReady hands out the slots oldest first.
//
// A head's age (Poller.readySince, in memory only) starts when this process
// first finds it ready. It survives a failed listing, a wait on CI or approval,
// and a rate-limited review. It ends when the head is dispatched, becomes a
// skipped draft, or leaves its repository's open list (closed, merged, or
// replaced by a push).

// readyHead is a head found ready in this daemon cycle.
type readyHead struct {
	key   string
	job   Job
	since time.Time
}

// markReady records when key was first found ready and returns that time. A
// time already recorded is kept.
func (p *Poller) markReady(key string, now time.Time) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t, ok := p.readySince[key]; ok {
		return t
	}
	if p.readySince == nil {
		p.readySince = map[string]time.Time{}
	}
	p.readySince[key] = now
	return now
}

// forgetReady drops key's age.
func (p *Poller) forgetReady(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.readySince, key)
}

// pruneReady drops the ages of repo's heads that are not in prs, its freshly
// listed open pull requests. A repository that failed to list is not pruned.
func (p *Poller) pruneReady(repo string, prs []github.PullRequest) {
	open := make(map[string]bool, len(prs))
	for _, pr := range prs {
		open[headKey(repo, pr)] = true
	}
	prefix := strings.ToLower(repo) + "#"
	p.mu.Lock()
	defer p.mu.Unlock()
	for k := range p.readySince {
		if strings.HasPrefix(k, prefix) && !open[k] {
			delete(p.readySince, k)
		}
	}
}

// startReady gives the free slots to the cycle's ready heads, longest waiting
// first and in list order among equals, without blocking. The rest are marked
// queued.
//
// A rate limit the walk itself hit ends the walk but does not stop the heads
// found ready before it from starting: a limit that recurs late in every walk
// would otherwise stall dispatch for good, and a review that runs into a limit
// does not count as an attempt. Nothing starts on shutdown, or once a running
// review has reported a rate limit.
func (p *Poller) startReady(ctx context.Context, c *cycle, wg *sync.WaitGroup, ar *asyncRun) {
	slices.SortStableFunc(c.ready, func(a, b readyHead) int { return a.since.Compare(b.since) })
	halted := func() bool { return ctx.Err() != nil || ar.hasBackoff() }
	full := false
	for _, h := range c.ready {
		if halted() {
			return
		}
		repo, pr := h.job.Repo, h.job.PR
		waited := p.now().Sub(h.since).Round(time.Second).String()
		// Once one head finds no slot, a slot freed during this loop stays free
		// for the next cycle rather than going to a younger head.
		if !full {
			select {
			case ar.slots <- struct{}{}:
				// A running review may have hit a rate limit just now.
				if halted() {
					<-ar.slots
					return
				}
				p.forgetReady(h.key)
				p.log().Info("review slot acquired", "repo", repo, "pr", pr.Number, "sha", pr.HeadSHA, "waited", waited)
				p.start(ctx, h, c, ar, ar.slots, wg)
				continue
			default:
				full = true
			}
		}
		p.publishStatus(ctx, repo, pr.HeadSHA, h.key, "pending", "queued for review", "")
		c.update(func(s *Stats) { s.Queued++ })
		p.log().Info("all review slots busy; queued for review",
			"repo", repo, "pr", pr.Number, "sha", pr.HeadSHA, "waited", waited, "max_concurrent", p.limit())
	}
}

// start runs one review on a worker that owns an already acquired slot.
func (p *Poller) start(ctx context.Context, h readyHead, c *cycle, sink outcomeSink, slots chan struct{}, wg *sync.WaitGroup) {
	p.markInFlight(h.key)
	c.update(func(s *Stats) { s.Dispatched++ })
	wg.Add(1)
	go func() {
		// Clear in-flight state and release the slot only after review (and its
		// ledger write, failure count, or rate-limit backoff) has completed.
		defer func() {
			p.clearInFlight(h.key)
			<-slots
			wg.Done()
		}()
		// A rate limit says nothing about the head, so it keeps its place in
		// the daemon's queue. PollOnce records no ages.
		if p.review(ctx, h.job, sink) && !h.since.IsZero() {
			p.markReady(h.key, h.since)
		}
	}()
}
