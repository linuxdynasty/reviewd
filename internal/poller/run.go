package poller

import (
	"context"
	"sync"
	"time"

	"github.com/linuxdynasty/reviewd/internal/targets"
)

// asyncRun holds daemon-lifetime concurrency and worker-completion state across
// non-blocking polling cycles in Run.
type asyncRun struct {
	slots chan struct{}
	wg    sync.WaitGroup

	mu           sync.Mutex
	reviewed     int
	failed       int
	recErrors    int
	backoff      time.Duration
	backoffUntil time.Time
}

func newAsyncRun(limit int) *asyncRun {
	return &asyncRun{slots: make(chan struct{}, limit)}
}

func (a *asyncRun) noteReviewed() {
	a.mu.Lock()
	a.reviewed++
	a.mu.Unlock()
}

func (a *asyncRun) noteFailed() {
	a.mu.Lock()
	a.failed++
	a.mu.Unlock()
}

func (a *asyncRun) noteRecordError() {
	a.mu.Lock()
	a.recErrors++
	a.mu.Unlock()
}

func (a *asyncRun) noteBackoff(after time.Duration, now time.Time) {
	a.mu.Lock()
	if after > a.backoff {
		a.backoff = after
	}
	if until := now.Add(after); until.After(a.backoffUntil) {
		a.backoffUntil = until
	}
	a.mu.Unlock()
}

func (a *asyncRun) hasBackoff() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.backoff > 0
}

// drainInto folds outcomes completed by background workers into st and resets
// the pending counters and backoff (since Run is about to sleep at least st.Backoff).
func (a *asyncRun) drainInto(st *Stats) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st.Reviewed += a.reviewed
	st.Failed += a.failed
	st.RecordErrors += a.recErrors
	if a.backoff > st.Backoff {
		st.Backoff = a.backoff
	}
	a.reviewed = 0
	a.failed = 0
	a.recErrors = 0
	a.backoff = 0
	a.backoffUntil = time.Time{}
}

// consumeBackoff returns any remaining backoff duration recorded by a worker
// while Run was sleeping between cycles, and clears it so it is honored once.
func (a *asyncRun) consumeBackoff(now time.Time) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.backoff == 0 {
		return 0
	}
	rem := a.backoffUntil.Sub(now)
	a.backoff = 0
	a.backoffUntil = time.Time{}
	if rem < 0 {
		return 0
	}
	return rem
}

// pollAsync runs one non-blocking daemon cycle: it lists open PRs, updates
// commit statuses, skips heads already in flight, and then dispatches the
// longest-waiting ready heads into free concurrency slots without waiting for
// running reviews to finish.
func (p *Poller) pollAsync(ctx context.Context, repos []targets.Resolved, ar *asyncRun) Stats {
	c := cycle{seen: map[string]bool{}, ar: ar}
	start := time.Now()
	p.pollRepos(ctx, repos, &c, ar.slots, &ar.wg, ar)
	p.startReady(ctx, &c, &ar.wg, ar)
	st := c.st
	ar.drainInto(&st)
	if st.RepoErrors == 0 && st.Backoff == 0 && ctx.Err() == nil {
		p.forgetUnseen(c.seen)
	}
	p.logCycle(st, start)
	return st
}

// Run polls until ctx is cancelled. resolve produces the repositories to
// poll; it runs on the first cycle and then every refreshEvery cycles (at
// least every cycle if refreshEvery < 1). If a refresh fails and returns
// nothing, the previous list stays in use, so a GitHub outage does not stop
// reviews of known repositories.
//
// Reviews run on background worker goroutines bounded by MaxConcurrent so slow
// reviews never stall polling or status updates for other pull requests. After
// a rate limit the loop waits for the longer of interval and the requested
// backoff. On cancellation, Run waits for all in-flight workers to finish
// before returning.
func (p *Poller) Run(ctx context.Context, resolve func(context.Context) ([]targets.Resolved, error), interval time.Duration, refreshEvery int) {
	if refreshEvery < 1 {
		refreshEvery = 1
	}
	ar := newAsyncRun(p.limit())
	defer ar.wg.Wait()

	var current []targets.Resolved
	for n := 0; ctx.Err() == nil; n++ {
		if rem := ar.consumeBackoff(p.now()); rem > 0 {
			p.log().Info("honoring worker rate-limit backoff before next cycle", "backoff", rem.Round(time.Millisecond).String())
			select {
			case <-ctx.Done():
				return
			case <-time.After(rem):
			}
		}
		if n%refreshEvery == 0 {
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
		st := p.pollAsync(ctx, current, ar)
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
