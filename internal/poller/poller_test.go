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
	mu     sync.Mutex
	prs    map[string][]github.PullRequest
	errs   map[string]error
	called []string
}

func (f *fakeLister) ListOpenPRs(_ context.Context, repo string) ([]github.PullRequest, error) {
	f.mu.Lock()
	f.called = append(f.called, repo)
	err := f.errs[repo]
	prs := f.prs[repo]
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return prs, nil
}

// fakeReviewer records jobs and can fail or panic per PR number.
type fakeReviewer struct {
	mu      sync.Mutex
	jobs    []Job
	failPR  map[int]error
	panicPR map[int]bool
	result  Result
}

func (r *fakeReviewer) Review(_ context.Context, j Job) (Result, error) {
	r.mu.Lock()
	r.jobs = append(r.jobs, j)
	r.mu.Unlock()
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
		out[i] = targets.Resolved{FullName: n, Engine: "muse", Model: "m1", ReasoningEffort: "xhigh"}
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
	if len(rev.jobs) != 1 || rev.jobs[0].Repush || rev.jobs[0].Engine != "muse" || rev.jobs[0].Model != "m1" || rev.jobs[0].ReasoningEffort != "xhigh" {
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
	p.PollConcurrency = 1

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

func TestRunReportsEachCycleToOnCycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "a")}}}
	p := newPoller(lister, newStore(), &fakeReviewer{})
	var got []Stats
	p.OnCycle = func(st Stats) {
		got = append(got, st)
		if st.AlreadyReviewed == 1 || len(got) >= 50 {
			cancel()
		}
	}
	resolve := func(context.Context) ([]targets.Resolved, error) { return repos("o/r"), nil }
	p.Run(ctx, resolve, time.Millisecond, 1)

	if len(got) < 2 {
		t.Fatalf("OnCycle calls = %d, want at least 2", len(got))
	}
	if got[0].Dispatched != 1 {
		t.Errorf("cycle 0 = %+v, want Dispatched=1", got[0])
	}
	totalReviewed := 0
	for _, st := range got {
		totalReviewed += st.Reviewed
	}
	if totalReviewed != 1 || got[len(got)-1].AlreadyReviewed != 1 {
		t.Errorf("cycles = %+v, want 1 total review and the final cycle to skip as AlreadyReviewed", got)
	}
}

func TestRereviewReviewsAHeadThatWasAlreadyReviewedAsARepush(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{result: Result{ReviewID: "42"}}
	p := newPoller(lister, store, rev)
	p.PollOnce(context.Background(), repos("o/r"))

	p.Rereview = true
	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.Reviewed != 1 || st.AlreadyReviewed != 0 {
		t.Fatalf("stats = %+v, want the reviewed head reviewed again", st)
	}
	if len(rev.jobs) != 2 || !rev.jobs[1].Repush {
		t.Errorf("jobs = %+v, want the second job flagged as a repush so earlier findings are checked, not repeated blindly", rev.jobs)
	}
	if len(store.records) != 1 {
		t.Errorf("records = %d, want the original row left as it was", len(store.records))
	}
}

func TestRereviewStillSkipsDraftsWhenConfigured(t *testing.T) {
	draft := pr(8, "ddd")
	draft.Draft = true
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {draft}}}
	rev := &fakeReviewer{}
	p := newPoller(lister, newStore(), rev)
	p.Rereview = true
	if st := p.PollOnce(context.Background(), repos("o/r")); st.Drafts != 1 || len(rev.jobs) != 0 {
		t.Errorf("stats = %+v, jobs = %d, want the draft skipped", st, len(rev.jobs))
	}
}

func TestRereviewWithoutThePollerFlagStillSkipsReviewedHeads(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{}
	p := newPoller(lister, store, rev)
	p.PollOnce(context.Background(), repos("o/r"))
	if st := p.PollOnce(context.Background(), repos("o/r")); st.AlreadyReviewed != 1 || len(rev.jobs) != 1 {
		t.Errorf("stats = %+v, jobs = %d, want the default behavior unchanged", st, len(rev.jobs))
	}
}

func TestRereviewOfAHeadWithNoLedgerRowStillRecordsIt(t *testing.T) {
	// --rereview leaves a head's first review as its record. A head that has no
	// row yet has no first review, so the review posted now is the record.
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{result: Result{ReviewID: "42"}}
	p := newPoller(lister, store, rev)
	p.Rereview = true

	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.Reviewed != 1 {
		t.Fatalf("stats = %+v, want the head reviewed", st)
	}
	if len(store.records) != 1 {
		t.Errorf("records = %d, want 1: the daemon and status must know this head was reviewed", len(store.records))
	}
}
