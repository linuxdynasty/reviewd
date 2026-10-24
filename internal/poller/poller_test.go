package poller

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

// fakeStore is an in-memory Store.
type fakeStore struct {
	mu      sync.Mutex
	rows    map[string]ledger.Entry
	recErr  error
	records []ledger.Entry
}

func newStore() *fakeStore { return &fakeStore{rows: map[string]ledger.Entry{}} }

func rowKey(repo string, pr int, sha string) string { return repo + "#" + string(rune(pr)) + "@" + sha }

func (s *fakeStore) Reviewed(_ context.Context, repo string, pr int, sha string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.rows[rowKey(repo, pr, sha)]
	return ok, nil
}

func (s *fakeStore) HasPriorReview(_ context.Context, repo string, pr int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.rows {
		if e.Repo == repo && e.PR == pr {
			return true, nil
		}
	}
	return false, nil
}

func (s *fakeStore) Record(_ context.Context, e ledger.Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recErr != nil {
		return s.recErr
	}
	s.rows[rowKey(e.Repo, e.PR, e.HeadSHA)] = e
	s.records = append(s.records, e)
	return nil
}

// fakeLister serves canned PRs per repo and records which repos were asked.
type fakeLister struct {
	prs    map[string][]github.PullRequest
	errs   map[string]error
	called []string
}

func (f *fakeLister) ListOpenPRs(_ context.Context, repo string) ([]github.PullRequest, error) {
	f.called = append(f.called, repo)
	if err := f.errs[repo]; err != nil {
		return nil, err
	}
	return f.prs[repo], nil
}

// fakeReviewer records jobs and can fail or panic per PR number.
type fakeReviewer struct {
	jobs    []Job
	failPR  map[int]error
	panicPR map[int]bool
	result  Result
}

func (r *fakeReviewer) Review(_ context.Context, j Job) (Result, error) {
	r.jobs = append(r.jobs, j)
	if r.panicPR[j.PR.Number] {
		panic("engine blew up")
	}
	if err := r.failPR[j.PR.Number]; err != nil {
		return Result{}, err
	}
	return r.result, nil
}

func pr(n int, sha string) github.PullRequest {
	return github.PullRequest{Number: n, Title: "t", HeadSHA: sha, BaseRef: "main"}
}

func newPoller(l PRLister, s Store, r Reviewer) *Poller {
	return &Poller{Lister: l, Store: s, Reviewer: r, SkipDrafts: true,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func repos(names ...string) []targets.Resolved {
	out := make([]targets.Resolved, len(names))
	for i, n := range names {
		out[i] = targets.Resolved{FullName: n, Engine: "muse", Model: "m1"}
	}
	return out
}

func TestPollOnceReviewsNewHeadAndRecordsIt(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{result: Result{ReviewID: "42", P0: 0, P1: 2, P2: 3}}
	p := newPoller(lister, store, rev)

	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.Reviewed != 1 || st.Failed != 0 {
		t.Fatalf("stats = %+v, want 1 reviewed", st)
	}
	if len(rev.jobs) != 1 || rev.jobs[0].Repush || rev.jobs[0].Engine != "muse" || rev.jobs[0].Model != "m1" {
		t.Errorf("job = %+v, want first review with engine settings", rev.jobs)
	}
	if len(store.records) != 1 {
		t.Fatalf("records = %d, want 1", len(store.records))
	}
	e := store.records[0]
	if e.ReviewID != "42" || e.P1 != 2 || e.P2 != 3 || e.Engine != "muse" || e.HeadSHA != "aaa" {
		t.Errorf("entry = %+v, want counts, id and engine recorded", e)
	}

	st = p.PollOnce(context.Background(), repos("o/r"))
	if st.Reviewed != 0 || st.AlreadyReviewed != 1 || len(rev.jobs) != 1 {
		t.Errorf("second poll stats = %+v, jobs = %d; want no re-review of the same head", st, len(rev.jobs))
	}
}

func TestNewHeadOnReviewedPRIsARepush(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{}
	p := newPoller(lister, store, rev)
	p.PollOnce(context.Background(), repos("o/r"))

	lister.prs["o/r"] = []github.PullRequest{pr(7, "bbb")}
	p.PollOnce(context.Background(), repos("o/r"))

	if len(rev.jobs) != 2 || !rev.jobs[1].Repush {
		t.Errorf("jobs = %+v, want the second job flagged as a repush", rev.jobs)
	}
}

func TestFailedReviewIsNotRecordedAndIsRetried(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa"), pr(8, "bbb")}}}
	rev := &fakeReviewer{failPR: map[int]error{7: errors.New("engine exited 1")}}
	p := newPoller(lister, store, rev)

	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.Failed != 1 || st.Reviewed != 1 {
		t.Fatalf("stats = %+v, want 1 failed and 1 reviewed (a failure must not stop PR 8)", st)
	}
	if ok, _ := store.Reviewed(context.Background(), "o/r", 7, "aaa"); ok {
		t.Fatal("failed review was recorded; it would never be retried")
	}

	rev.failPR = nil
	st = p.PollOnce(context.Background(), repos("o/r"))
	if st.Reviewed != 1 || st.AlreadyReviewed != 1 {
		t.Errorf("retry stats = %+v, want PR 7 reviewed and PR 8 skipped", st)
	}
}

func TestPanickingEngineCountsAsFailureNotCrash(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa"), pr(8, "bbb")}}}
	rev := &fakeReviewer{panicPR: map[int]bool{7: true}}
	p := newPoller(lister, store, rev)

	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.Failed != 1 || st.Reviewed != 1 {
		t.Errorf("stats = %+v, want the panic contained as 1 failure", st)
	}
}

func TestDraftsAreSkippedOnlyWhenConfigured(t *testing.T) {
	draft := pr(7, "aaa")
	draft.Draft = true
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {draft}}}

	rev := &fakeReviewer{}
	p := newPoller(lister, newStore(), rev)
	if st := p.PollOnce(context.Background(), repos("o/r")); st.Reviewed != 0 || st.Drafts != 1 {
		t.Errorf("stats = %+v, want the draft skipped", st)
	}

	rev2 := &fakeReviewer{}
	p2 := newPoller(lister, newStore(), rev2)
	p2.SkipDrafts = false
	if st := p2.PollOnce(context.Background(), repos("o/r")); st.Reviewed != 1 {
		t.Errorf("stats = %+v, want the draft reviewed when skip_drafts is off", st)
	}
}

func TestOneBadRepoDoesNotStopTheOthers(t *testing.T) {
	lister := &fakeLister{
		prs:  map[string][]github.PullRequest{"o/good": {pr(1, "aaa")}},
		errs: map[string]error{"o/bad": errors.New("500 server error")},
	}
	rev := &fakeReviewer{}
	p := newPoller(lister, newStore(), rev)

	st := p.PollOnce(context.Background(), repos("o/bad", "o/good"))
	if st.Reviewed != 1 || st.RepoErrors != 1 {
		t.Errorf("stats = %+v, want o/good reviewed and 1 repo error", st)
	}
}

func TestRateLimitStopsTheCycleAndReportsBackoff(t *testing.T) {
	lister := &fakeLister{
		prs:  map[string][]github.PullRequest{"o/c": {pr(1, "aaa")}},
		errs: map[string]error{"o/b": &github.RateLimitError{RetryAfter: 45 * time.Second}},
	}
	p := newPoller(lister, newStore(), &fakeReviewer{})

	st := p.PollOnce(context.Background(), repos("o/a", "o/b", "o/c"))
	if st.Backoff != 45*time.Second {
		t.Errorf("Backoff = %v, want 45s", st.Backoff)
	}
	for _, called := range lister.called {
		if called == "o/c" {
			t.Error("kept hitting the API after a rate limit")
		}
	}
}

func TestRecordFailureIsCountedLoudly(t *testing.T) {
	store := newStore()
	store.recErr = errors.New("disk full")
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	p := newPoller(lister, store, &fakeReviewer{})

	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.RecordErrors != 1 {
		t.Errorf("stats = %+v, want RecordErrors=1 so a posted-but-unrecorded review is visible", st)
	}
}

func TestCancelledContextStopsBeforeNextReview(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "a"), pr(2, "b"), pr(3, "c")}}}
	rev := &cancelAfterFirst{cancel: cancel}
	p := newPoller(lister, newStore(), rev)

	p.PollOnce(ctx, repos("o/r"))
	if rev.calls != 1 {
		t.Errorf("reviews started = %d, want 1 (shutdown must not start more work)", rev.calls)
	}
}

type cancelAfterFirst struct {
	cancel func()
	calls  int
}

func (c *cancelAfterFirst) Review(_ context.Context, _ Job) (Result, error) {
	c.calls++
	c.cancel()
	return Result{}, nil
}

func TestRunKeepsLastRepoListWhenResolveFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "a")}}}
	p := newPoller(lister, newStore(), &fakeReviewer{})

	calls := 0
	resolve := func(context.Context) ([]targets.Resolved, error) {
		calls++
		switch calls {
		case 1:
			return repos("o/r"), nil
		case 2:
			return nil, errors.New("github is down")
		default:
			cancel()
			return nil, errors.New("github is down")
		}
	}
	p.Run(ctx, resolve, time.Millisecond, 1)

	seen := 0
	for _, c := range lister.called {
		if c == "o/r" {
			seen++
		}
	}
	if seen < 2 {
		t.Errorf("o/r polled %d times, want at least 2: a failed refresh must not drop the known repos", seen)
	}
}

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

func TestAHeadThatKeepsFailingIsGivenUpOnUntilItChanges(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{failPR: map[int]error{7: errors.New("engine returned garbage")}}
	p := newPoller(lister, store, rev)
	p.MaxAttempts = 3

	var last Stats
	for i := 0; i < 6; i++ {
		last = p.PollOnce(context.Background(), repos("o/r"))
	}
	if len(rev.jobs) != 3 {
		t.Errorf("reviews attempted = %d, want 3: a poison head must not be re-billed every cycle", len(rev.jobs))
	}
	if last.GivenUp != 1 {
		t.Errorf("last stats = %+v, want GivenUp=1 so an operator can see it", last)
	}

	lister.prs["o/r"] = []github.PullRequest{pr(7, "bbb")} // the author pushed a fix
	rev.failPR = nil
	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.Reviewed != 1 {
		t.Errorf("stats = %+v, want the new head reviewed", st)
	}
}

func TestRateLimitedAttemptsDoNotCountTowardGivingUp(t *testing.T) {
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{failPR: map[int]error{7: &github.RateLimitError{RetryAfter: time.Second}}}
	p := newPoller(lister, newStore(), rev)
	p.MaxAttempts = 2

	for i := 0; i < 5; i++ {
		p.PollOnce(context.Background(), repos("o/r"))
	}
	if len(rev.jobs) != 5 {
		t.Errorf("attempts = %d, want 5: GitHub throttling is not the head's fault", len(rev.jobs))
	}
}

func TestZeroMaxAttemptsMeansTheDefaultOfThree(t *testing.T) {
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{failPR: map[int]error{7: errors.New("boom")}}
	p := newPoller(lister, newStore(), rev)
	for i := 0; i < 8; i++ {
		p.PollOnce(context.Background(), repos("o/r"))
	}
	if len(rev.jobs) != DefaultMaxAttempts {
		t.Errorf("attempts = %d, want %d", len(rev.jobs), DefaultMaxAttempts)
	}
}

func TestGivenUpHeadGetsAFreshStartWhenItLeavesAndReturns(t *testing.T) {
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{failPR: map[int]error{7: errors.New("boom")}}
	p := newPoller(lister, newStore(), rev)
	p.MaxAttempts = 1
	p.PollOnce(context.Background(), repos("o/r"))
	p.PollOnce(context.Background(), repos("o/r"))
	if len(rev.jobs) != 1 {
		t.Fatalf("attempts = %d, want 1", len(rev.jobs))
	}

	lister.prs["o/r"] = nil // closed
	p.PollOnce(context.Background(), repos("o/r"))
	lister.prs["o/r"] = []github.PullRequest{pr(7, "aaa")} // reopened
	p.PollOnce(context.Background(), repos("o/r"))
	if len(rev.jobs) != 2 {
		t.Errorf("attempts = %d, want 2: a reopened PR deserves another try, and the failure map must not grow forever", len(rev.jobs))
	}
}

func TestFailureMemoryIsKeptWhenAListingFails(t *testing.T) {
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{failPR: map[int]error{7: errors.New("boom")}}
	p := newPoller(lister, newStore(), rev)
	p.MaxAttempts = 1
	p.PollOnce(context.Background(), repos("o/r"))

	lister.errs = map[string]error{"o/r": errors.New("github 500")}
	p.PollOnce(context.Background(), repos("o/r")) // nothing was seen, but only because the listing failed
	lister.errs = nil
	p.PollOnce(context.Background(), repos("o/r"))
	if len(rev.jobs) != 1 {
		t.Errorf("attempts = %d, want 1: an outage must not reset the give-up memory", len(rev.jobs))
	}
}

func TestRunReportsEachCycleToOnCycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "a")}}}
	p := newPoller(lister, newStore(), &fakeReviewer{})
	var got []Stats
	p.OnCycle = func(st Stats) {
		got = append(got, st)
		if len(got) == 2 {
			cancel()
		}
	}
	resolve := func(context.Context) ([]targets.Resolved, error) { return repos("o/r"), nil }
	p.Run(ctx, resolve, time.Millisecond, 1)

	if len(got) != 2 {
		t.Fatalf("OnCycle calls = %d, want 2", len(got))
	}
	if got[0].Reviewed != 1 || got[1].AlreadyReviewed != 1 {
		t.Errorf("cycles = %+v, want the first to review and the second to skip", got)
	}
}
