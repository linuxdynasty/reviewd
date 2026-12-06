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
// and up to maxTransientKeeps rate-limited reviews in a row. It ends when the
// head is dispatched, becomes a skipped draft, leaves its repository's open
// list (closed, merged, or replaced by a push), or its repository leaves the
// targets. A head that leaves while it is being reviewed keeps its entry until
// the review ends, and gets its place back only if it is listed again by then.

// maxTransientKeeps is how many rate-limited reviews in a row leave a head its
// place in the queue. Further ones send it to the back, so a head that always
// fails this way cannot hold the slots.
const maxTransientKeeps = 3

// readyState is a head's place in the daemon's queue.
type readyState struct {
	// since is when the head started waiting; zero means it is not waiting.
	since time.Time
	// transient counts the rate-limited reviews in a row.
	transient int
	// unlisted is set while a head under review is missing from the listing or
	// its repository from the targets.
	unlisted bool
}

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
	st := p.readySince[key]
	if st.since.IsZero() {
		st.since = now
		p.setReadyLocked(key, st)
	}
	return st.since
}

func (p *Poller) setReadyLocked(key string, st readyState) {
	if p.readySince == nil {
		p.readySince = map[string]readyState{}
	}
	p.readySince[key] = st
}

// forgetReady ends key's wait. Its count of rate-limited reviews stays.
func (p *Poller) forgetReady(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if st, ok := p.readySince[key]; ok {
		st.since = time.Time{}
		p.readySince[key] = st
	}
}

// finish clears the in-flight mark of a reviewed head and, in one step so that
// no listing falls between the two, settles its place in the queue. A rate
// limit says nothing about the head, so a head that is still listed gets its
// place back, unless it has had too many in a row. Any other result resets the
// count. PollOnce records no places.
func (p *Poller) finish(h readyHead, rateLimited bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.inFlight, h.key)
	if h.since.IsZero() {
		return
	}
	st := p.readySince[h.key]
	if !rateLimited || st.unlisted {
		delete(p.readySince, h.key)
		return
	}
	st.transient++
	if st.transient <= maxTransientKeeps {
		st.since = h.since
	}
	p.setReadyLocked(h.key, st)
}

// dropReadyLocked forgets a head that is no longer listed. A head under review
// is only marked, so that finish knows not to give it its place back.
func (p *Poller) dropReadyLocked(key string) {
	if !p.isInFlightLocked(key) {
		delete(p.readySince, key)
		return
	}
	st := p.readySince[key]
	st.unlisted = true
	p.setReadyLocked(key, st)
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
	for k, st := range p.readySince {
		switch {
		case !strings.HasPrefix(k, prefix):
		case open[k]:
			st.unlisted = false
			p.readySince[k] = st
		default:
			p.dropReadyLocked(k)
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
	reviewCtx, cancel := context.WithCancel(ctx)
	entry := p.markInFlight(h.key, h.job.Repo, h.job.PR.Number, h.job.PR.HeadSHA, cancel)
	c.update(func(s *Stats) { s.Dispatched++ })
	wg.Add(1)
	go func() {
		rateLimited := false
		// Clear in-flight state and release the slot only after review (and its
		// ledger write, failure count, or rate-limit backoff) has completed.
		defer func() {
			cancel()
			p.finish(h, rateLimited)
			<-slots
			wg.Done()
		}()
		rateLimited = p.review(ctx, reviewCtx, h.job, sink, entry)
	}()
}
