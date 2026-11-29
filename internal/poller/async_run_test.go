package poller

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

// dynamicLister lets tests change open PRs safely while Run is polling.
type dynamicLister struct {
	mu    sync.Mutex
	prs   map[string][]github.PullRequest
	calls int
	times []time.Time
}

func (l *dynamicLister) ListOpenPRs(_ context.Context, repo string) ([]github.PullRequest, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	l.times = append(l.times, time.Now())
	return append([]github.PullRequest(nil), l.prs[repo]...), nil
}

func (l *dynamicLister) set(repo string, prs []github.PullRequest) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.prs == nil {
		l.prs = map[string][]github.PullRequest{}
	}
	l.prs[repo] = append([]github.PullRequest(nil), prs...)
}

func (l *dynamicLister) callCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls
}

func (l *dynamicLister) callTimes() []time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]time.Time(nil), l.times...)
}

// perPRGate blocks individual PR numbers until their release channel closes.
type perPRGate struct {
	mu       sync.Mutex
	gates    map[int]chan struct{}
	errs     map[int]error
	started  map[int]int
	inflight int
	peak     int
}

func newPerPRGate() *perPRGate {
	return &perPRGate{
		gates:   map[int]chan struct{}{},
		errs:    map[int]error{},
		started: map[int]int{},
	}
}

func (g *perPRGate) block(prNum int) chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	ch := make(chan struct{})
	g.gates[prNum] = ch
	return ch
}

func (g *perPRGate) fail(prNum int, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.errs[prNum] = err
}

func (g *perPRGate) Review(_ context.Context, j Job) (Result, error) {
	g.mu.Lock()
	g.started[j.PR.Number]++
	g.inflight++
	if g.inflight > g.peak {
		g.peak = g.inflight
	}
	ch := g.gates[j.PR.Number]
	err := g.errs[j.PR.Number]
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		g.inflight--
		g.mu.Unlock()
	}()

	if ch != nil {
		<-ch
	}
	if err != nil {
		return Result{}, err
	}
	return Result{ReviewID: "100"}, nil
}

func (g *perPRGate) startsFor(prNum int) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.started[prNum]
}

func (g *perPRGate) currentInFlight() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.inflight
}

func (f *fakeStatuses) snapshot() []statusCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]statusCall(nil), f.calls...)
}

func (f *fakeStatuses) countFor(sha, state, desc string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.sha == sha && c.status.State == state && c.status.Description == desc {
			n++
		}
	}
	return n
}

func (s *fakeStore) recordCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.records)
}

func TestRunPollsAndDispatchesConcurrentlyWithoutBlockingOnSlowReview(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "sha1")}}}
	store := newStore()
	gate := newPerPRGate()
	rel1 := gate.block(1)
	rel2 := gate.block(2)
	statuses := &fakeStatuses{}

	p := newPoller(lister, store, gate)
	p.MaxConcurrent = 2
	p.Statuses = statuses

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	resolve := func(context.Context) ([]targets.Resolved, error) { return repos("o/r"), nil }
	go func() {
		defer close(done)
		p.Run(ctx, resolve, 10*time.Millisecond, 10)
	}()

	// Wait for PR 1 to start reviewing while blocked on rel1.
	waitFor(t, "PR 1 dispatched", func() bool { return gate.startsFor(1) == 1 })
	waitFor(t, "PR 1 pending status", func() bool { return statuses.countFor("sha1", "pending", "reviewing changes") == 1 })

	// While PR 1 is still blocked, PR 2 opens. Run must keep polling and dispatch PR 2.
	lister.set("o/r", []github.PullRequest{pr(1, "sha1"), pr(2, "sha2")})
	waitFor(t, "PR 2 dispatched while PR 1 still blocked", func() bool { return gate.startsFor(2) == 1 })
	waitFor(t, "PR 2 pending status while PR 1 still blocked", func() bool { return statuses.countFor("sha2", "pending", "reviewing changes") == 1 })

	// Give the poller several extra ticks while both PRs are in flight.
	beforeCalls := lister.callCount()
	waitFor(t, "extra poll ticks while reviews in flight", func() bool { return lister.callCount() >= beforeCalls+3 })

	if got := gate.startsFor(1); got != 1 {
		t.Fatalf("PR 1 starts = %d, want 1 (must not double-dispatch while in flight)", got)
	}
	if got := gate.startsFor(2); got != 1 {
		t.Fatalf("PR 2 starts = %d, want 1 (must not double-dispatch while in flight)", got)
	}
	if got := statuses.countFor("sha1", "pending", "reviewing changes"); got != 1 {
		t.Fatalf("PR 1 pending status calls = %d, want 1 (must not overwrite status while in flight)", got)
	}

	// Release both reviews and wait for ledger records before shutdown.
	close(rel1)
	close(rel2)
	waitFor(t, "both reviews recorded", func() bool { return store.recordCount() == 2 })

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not exit after cancel")
	}
}

func TestRunQueuesWhenAllSlotsBusyWithoutBlockingPollLoop(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{
		"o/r": {pr(1, "sha1"), pr(2, "sha2"), pr(3, "sha3")},
	}}
	store := newStore()
	gate := newPerPRGate()
	rel1 := gate.block(1)
	rel2 := gate.block(2)
	statuses := &fakeStatuses{}

	p := newPoller(lister, store, gate)
	p.MaxConcurrent = 1
	p.Statuses = statuses

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	resolve := func(context.Context) ([]targets.Resolved, error) { return repos("o/r"), nil }
	go func() {
		defer close(done)
		p.Run(ctx, resolve, 10*time.Millisecond, 10)
	}()

	// PR 1 occupies the single slot; PR 2 and PR 3 must get pending queued status
	// without blocking the poll loop.
	waitFor(t, "PR 1 started", func() bool { return gate.startsFor(1) == 1 })
	waitFor(t, "PR 2 queued status", func() bool { return statuses.countFor("sha2", "pending", "queued for review") == 1 })
	waitFor(t, "PR 3 queued status", func() bool { return statuses.countFor("sha3", "pending", "queued for review") == 1 })

	// Poll loop keeps ticking while PR 1 is blocked; queued status stays deduplicated.
	waitFor(t, "multiple poll cycles while slot full", func() bool { return lister.callCount() >= 3 })
	if gate.startsFor(2) != 0 || gate.startsFor(3) != 0 {
		t.Fatalf("PR 2 starts=%d PR 3 starts=%d, want 0 while slot full", gate.startsFor(2), gate.startsFor(3))
	}
	if got := statuses.countFor("sha2", "pending", "queued for review"); got != 1 {
		t.Fatalf("PR 2 queued status count = %d, want 1 (deduplicated)", got)
	}

	// Free slot 1 -> PR 2 dispatches on a later tick.
	close(rel1)
	waitFor(t, "PR 2 dispatched after PR 1 frees slot", func() bool { return gate.startsFor(2) == 1 })
	waitFor(t, "PR 2 transitions to reviewing", func() bool { return statuses.countFor("sha2", "pending", "reviewing changes") == 1 })

	// Free slot 2 -> PR 3 dispatches and completes.
	close(rel2)
	waitFor(t, "all 3 PRs recorded", func() bool { return store.recordCount() == 3 })

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not exit after cancel")
	}
}

func TestRunForgetUnseenPreservesInFlightState(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "sha1")}}}
	store := newStore()
	gate := newPerPRGate()
	rel1 := gate.block(1)
	statuses := &fakeStatuses{}

	p := newPoller(lister, store, gate)
	p.MaxConcurrent = 2
	p.Statuses = statuses

	key1 := headKey("o/r", pr(1, "sha1"))
	p.noteFailure(key1)
	p.markPending(key1, time.Now())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	resolve := func(context.Context) ([]targets.Resolved, error) { return repos("o/r"), nil }
	go func() {
		defer close(done)
		p.Run(ctx, resolve, 10*time.Millisecond, 10)
	}()

	waitFor(t, "PR 1 in flight", func() bool { return gate.startsFor(1) == 1 })
	waitFor(t, "PR 1 status recorded", func() bool { return statuses.countFor("sha1", "pending", "reviewing changes") == 1 })

	// PR 1 vanishes from open PRs (e.g. force-pushed or closed) while review is still running.
	lister.set("o/r", nil)
	before := lister.callCount()
	waitFor(t, "clean poll cycles after PR 1 disappeared", func() bool { return lister.callCount() >= before+3 })

	p.mu.Lock()
	_, hasFail := p.failures[key1]
	_, hasPending := p.firstPending[key1]
	_, hasStatus := p.lastStatus[key1]
	p.mu.Unlock()
	if !hasFail || !hasPending || !hasStatus {
		t.Fatalf("forgetUnseen evicted in-flight state: fail=%v pending=%v status=%v", hasFail, hasPending, hasStatus)
	}

	// Once PR 1 finishes, subsequent clean poll cycle evicts the unseen state.
	close(rel1)
	waitFor(t, "PR 1 review finished", func() bool { return gate.currentInFlight() == 0 })
	waitFor(t, "state evicted after PR 1 left inFlight", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return len(p.failures) == 0 && len(p.firstPending) == 0 && len(p.lastStatus) == 0
	})

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not exit after cancel")
	}
}

func TestRunGracefulShutdownWaitsForInFlightWorkers(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "sha1")}}}
	store := newStore()
	gate := newPerPRGate()
	rel1 := gate.block(1)

	p := newPoller(lister, store, gate)
	p.MaxConcurrent = 2

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	resolve := func(context.Context) ([]targets.Resolved, error) { return repos("o/r"), nil }
	go func() {
		defer close(done)
		p.Run(ctx, resolve, 10*time.Millisecond, 10)
	}()

	waitFor(t, "PR 1 in flight", func() bool { return gate.startsFor(1) == 1 })
	cancel()

	select {
	case <-done:
		t.Fatal("Run returned before in-flight worker finished")
	case <-time.After(50 * time.Millisecond):
	}

	close(rel1)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not exit after in-flight worker completed")
	}
	if store.recordCount() != 1 {
		t.Fatalf("records = %d, want 1 (in-flight review must complete on graceful shutdown)", store.recordCount())
	}
}

func TestRunHonorsWorkerRateLimitBackoffOnNextCycle(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "sha1")}}}
	store := newStore()
	gate := newPerPRGate()
	rel1 := gate.block(1)
	gate.fail(1, &github.RateLimitError{RetryAfter: 150 * time.Millisecond})

	cycleDone := make(chan struct{}, 16)
	p := newPoller(lister, store, gate)
	p.MaxConcurrent = 2
	p.OnCycle = func(Stats) {
		select {
		case cycleDone <- struct{}{}:
		default:
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	resolve := func(context.Context) ([]targets.Resolved, error) { return repos("o/r"), nil }
	go func() {
		defer close(done)
		p.Run(ctx, resolve, 20*time.Millisecond, 10)
	}()

	waitFor(t, "PR 1 started", func() bool { return gate.startsFor(1) == 1 })
	select {
	case <-cycleDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for cycle 0 to finish without blocking on PR 1")
	}

	// Trigger the worker rate limit while Run is sleeping between cycles.
	callsBefore := lister.callCount()
	rlAt := time.Now()
	close(rel1)

	waitFor(t, "worker finished rate-limited review", func() bool { return gate.currentInFlight() == 0 })
	gate.fail(1, nil)

	waitFor(t, "next poll after backoff", func() bool { return lister.callCount() > callsBefore })
	times := lister.callTimes()
	nextPoll := times[callsBefore]
	if elapsed := nextPoll.Sub(rlAt); elapsed < 100*time.Millisecond {
		t.Fatalf("next poll ran only %v after 150ms worker rate limit backoff (calls=%d)", elapsed, len(times))
	}

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not exit after cancel")
	}
}
