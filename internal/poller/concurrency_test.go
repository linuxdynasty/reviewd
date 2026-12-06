package poller

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
)

// gateReviewer blocks every review until release is closed and tracks how many
// reviews are in flight at once.
type gateReviewer struct {
	release  chan struct{}
	mu       sync.Mutex
	inflight int
	peak     int
	started  []int
	rateLim  map[int]bool
}

func newGate() *gateReviewer {
	return &gateReviewer{release: make(chan struct{}), rateLim: map[int]bool{}}
}

func (g *gateReviewer) Review(_ context.Context, j Job) (Result, error) {
	g.mu.Lock()
	g.inflight++
	if g.inflight > g.peak {
		g.peak = g.inflight
	}
	g.started = append(g.started, j.PR.Number)
	limited := g.rateLim[j.PR.Number]
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.inflight--
		g.mu.Unlock()
	}()
	if limited {
		return Result{}, &github.RateLimitError{RetryAfter: 30 * time.Second}
	}
	<-g.release
	return Result{ReviewID: "1"}, nil
}

func (g *gateReviewer) snapshot() (inflight, peak int, started []int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.inflight, g.peak, append([]int(nil), g.started...)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func manyPRs(n int) []github.PullRequest {
	prs := make([]github.PullRequest, n)
	for i := range prs {
		prs[i] = pr(i+1, "sha"+string(rune('a'+i)))
	}
	return prs
}

func TestReviewsRunConcurrentlyUpToTheMax(t *testing.T) {
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": manyPRs(6)}}
	gate := newGate()
	p := newPoller(lister, newStore(), gate)
	p.MaxConcurrent = 3

	done := make(chan Stats)
	go func() { done <- p.PollOnce(context.Background(), repos("o/r")) }()

	waitFor(t, "three reviews in flight", func() bool { n, _, _ := gate.snapshot(); return n == 3 })
	time.Sleep(30 * time.Millisecond) // give a fourth review the chance to start wrongly
	if n, _, _ := gate.snapshot(); n != 3 {
		t.Fatalf("in flight = %d, want exactly the cap of 3", n)
	}
	close(gate.release)
	st := <-done

	if _, peak, _ := gate.snapshot(); peak != 3 {
		t.Errorf("peak concurrency = %d, want 3", peak)
	}
	if st.Reviewed != 6 {
		t.Errorf("stats = %+v, want all 6 reviewed once the slots free up", st)
	}
}

func TestZeroMaxConcurrentMeansSerial(t *testing.T) {
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": manyPRs(4)}}
	gate := newGate()
	close(gate.release)
	p := newPoller(lister, newStore(), gate)

	p.PollOnce(context.Background(), repos("o/r"))
	if _, peak, _ := gate.snapshot(); peak != 1 {
		t.Errorf("peak concurrency = %d, want 1 when MaxConcurrent is unset", peak)
	}
}

func TestConcurrentCycleRecordsEveryReviewExactlyOnce(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/a": manyPRs(10), "o/b": manyPRs(10)}}
	gate := newGate()
	close(gate.release)
	p := newPoller(lister, store, gate)
	p.MaxConcurrent = 4

	st := p.PollOnce(context.Background(), repos("o/a", "o/b"))
	if st.Reviewed != 20 || st.Failed != 0 || st.PRsSeen != 20 {
		t.Errorf("stats = %+v, want 20 reviewed", st)
	}
	if len(store.records) != 20 {
		t.Errorf("records = %d, want 20", len(store.records))
	}
	if _, _, started := gate.snapshot(); len(started) != 20 {
		t.Errorf("reviews started = %d, want 20 (no PR reviewed twice in one cycle)", len(started))
	}
}

func TestRateLimitInOneReviewStopsStartingNewOnes(t *testing.T) {
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": manyPRs(6)}}
	gate := newGate()
	gate.rateLim[1] = true
	p := newPoller(lister, newStore(), gate)
	p.MaxConcurrent = 2

	done := make(chan Stats)
	go func() { done <- p.PollOnce(context.Background(), repos("o/r")) }()
	waitFor(t, "the rate limited review to start", func() bool { _, _, s := gate.snapshot(); return len(s) >= 1 })
	time.Sleep(30 * time.Millisecond)
	close(gate.release)
	st := <-done

	if st.Backoff != 30*time.Second {
		t.Errorf("Backoff = %v, want 30s", st.Backoff)
	}
	if _, _, started := gate.snapshot(); len(started) > 2 {
		t.Errorf("started %v, want no new review after the rate limit (at most the 2 already in flight)", started)
	}
}

func TestCancellationDoesNotStrandRunningReviews(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": manyPRs(5)}}
	gate := newGate()
	p := newPoller(lister, newStore(), gate)
	p.MaxConcurrent = 2

	done := make(chan Stats)
	go func() { done <- p.PollOnce(ctx, repos("o/r")) }()
	waitFor(t, "two reviews in flight", func() bool { n, _, _ := gate.snapshot(); return n == 2 })
	cancel()
	close(gate.release)
	st := <-done

	if _, _, started := gate.snapshot(); len(started) != 2 {
		t.Errorf("started %v, want only the 2 in flight at cancellation", started)
	}
	if st.Reviewed != 2 {
		t.Errorf("stats = %+v, want the 2 running reviews to finish and be recorded", st)
	}
}

func TestInFlightCountReflectsRunningReviews(t *testing.T) {
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": manyPRs(3)}}
	gate := newGate()
	p := newPoller(lister, newStore(), gate)
	p.MaxConcurrent = 2

	if got := p.InFlightCount(); got != 0 {
		t.Fatalf("InFlightCount() before poll = %d, want 0", got)
	}

	done := make(chan Stats)
	go func() { done <- p.PollOnce(context.Background(), repos("o/r")) }()

	waitFor(t, "two reviews in flight", func() bool { n, _, _ := gate.snapshot(); return n == 2 })
	if got := p.InFlightCount(); got != 2 {
		t.Errorf("InFlightCount() while 2 running = %d, want 2", got)
	}
	close(gate.release)
	<-done

	if got := p.InFlightCount(); got != 0 {
		t.Errorf("InFlightCount() after poll = %d, want 0", got)
	}
}
