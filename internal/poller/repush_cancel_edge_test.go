package poller

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

type statusCtxCall struct {
	repo   string
	sha    string
	state  string
	ctxErr error
}

// ctxCheckingStatuses records commit status calls along with ctx.Err() and
// fails CreateCommitStatus when ctx is already cancelled, mirroring HTTP calls.
type ctxCheckingStatuses struct {
	mu    sync.Mutex
	calls []statusCtxCall
}

func (s *ctxCheckingStatuses) CreateCommitStatus(ctx context.Context, repo, sha string, status github.CommitStatus) error {
	err := ctx.Err()
	s.mu.Lock()
	s.calls = append(s.calls, statusCtxCall{repo: repo, sha: sha, state: status.State, ctxErr: err})
	s.mu.Unlock()
	return err
}

// hookStore runs an optional callback inside Reviewed to synchronize tests
// deterministically between cancelSuperseded and a later dispatch in the same cycle.
type hookStore struct {
	*fakeStore
	mu         sync.Mutex
	onReviewed func(repo string, prNum int, sha string)
}

func (s *hookStore) setOnReviewed(fn func(repo string, prNum int, sha string)) {
	s.mu.Lock()
	s.onReviewed = fn
	s.mu.Unlock()
}

func (s *hookStore) Reviewed(ctx context.Context, repo string, prNum int, sha string) (bool, error) {
	s.mu.Lock()
	fn := s.onReviewed
	s.mu.Unlock()
	if fn != nil {
		fn(repo, prNum, sha)
	}
	return s.fakeStore.Reviewed(ctx, repo, prNum, sha)
}

type rateLimitOnCancelReviewer struct {
	started    chan struct{}
	holdCancel chan struct{}
	err        error
}

func (r *rateLimitOnCancelReviewer) Review(ctx context.Context, _ Job) (Result, error) {
	select {
	case <-r.started:
	default:
		close(r.started)
	}
	<-ctx.Done()
	<-r.holdCancel
	return Result{}, r.err
}

func TestRepushPaginationDuplicateDoesNotRedispatchCancelledHead(t *testing.T) {
	modes := []struct {
		name            string
		pollConcurrency int
		targetRepos     []targets.Resolved
	}{
		{name: "serial", pollConcurrency: 1, targetRepos: repos("o/r")},
		{name: "concurrent", pollConcurrency: 2, targetRepos: repos("o/r", "o/other")},
	}
	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			lister := &dynamicLister{prs: map[string][]github.PullRequest{
				"o/r":     {pr(1, "sha1")},
				"o/other": nil,
			}}
			baseStore := newStore()
			if err := baseStore.Record(context.Background(), ledger.Entry{Repo: "o/r", PR: 2, HeadSHA: "other", ReviewID: "1"}); err != nil {
				t.Fatalf("seed PR 2: %v", err)
			}
			store := &hookStore{fakeStore: baseStore}
			rev, statuses := newCtxGateReviewer(), &fakeStatuses{}
			rev.block("o/r", 1, "sha1")

			p := newPoller(lister, store, rev)
			p.MaxConcurrent = 1
			p.PollConcurrency = tc.pollConcurrency
			p.Statuses = statuses
			ar := newAsyncRun(1)

			p.pollAsync(context.Background(), tc.targetRepos, ar)
			waitFor(t, "sha1 started", func() bool { s, _, _ := rev.counts("o/r", 1, "sha1"); return s == 1 })

			sha1Key := headKey("o/r", pr(1, "sha1"))
			// Ensure sha1 exits inFlight and frees its slot before dispatch visits
			// the stale pagination duplicate pr(1, "sha1") in the same cycle.
			store.setOnReviewed(func(_ string, prNum int, _ string) {
				if prNum != 2 {
					return
				}
				waitFor(t, "sha1 exited before dispatch", func() bool {
					return !p.isInFlight(sha1Key) && len(ar.slots) == 0
				})
				// Unblock any buggy re-dispatch of sha1 so assertions fail fast instead of hanging.
				rev.mu.Lock()
				delete(rev.gates, sha1Key)
				rev.mu.Unlock()
			})
			lister.set("o/r", []github.PullRequest{pr(2, "other"), pr(1, "sha1"), pr(1, "sha2")})
			p.pollAsync(context.Background(), tc.targetRepos, ar)
			ar.wg.Wait()

			started, cancelled, completed := rev.counts("o/r", 1, "sha1")
			if started != 1 || cancelled != 1 || completed != 0 {
				t.Fatalf("sha1 counts = (started=%d, cancelled=%d, completed=%d), want (1, 1, 0)", started, cancelled, completed)
			}
			if ok, _ := baseStore.Reviewed(context.Background(), "o/r", 1, "sha1"); ok {
				t.Fatal("superseded sha1 was recorded in ledger")
			}
			if ok, _ := baseStore.Reviewed(context.Background(), "o/r", 1, "sha2"); !ok {
				t.Fatal("new head sha2 was not reviewed and recorded")
			}
			// Superseded duplicate must not be marked seen, so forgetUnseen evicts stale state.
			p.mu.Lock()
			_, staleStatus := p.lastStatus[sha1Key]
			p.mu.Unlock()
			if staleStatus {
				t.Fatal("stale lastStatus entry for superseded sha1 was not evicted by forgetUnseen")
			}
		})
	}
}

func TestRepushPaginationDuplicateSkipsAlreadySupersededInFlightHead(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "sha1")}}}
	baseStore := newStore()
	if err := baseStore.Record(context.Background(), ledger.Entry{Repo: "o/r", PR: 2, HeadSHA: "other", ReviewID: "1"}); err != nil {
		t.Fatalf("seed PR 2: %v", err)
	}
	store := &hookStore{fakeStore: baseStore}
	rev := newCtxGateReviewer()
	rev.block("o/r", 1, "sha1")
	holdOld := rev.holdCancel("o/r", 1, "sha1")
	rel2 := rev.block("o/r", 1, "sha2")

	p := newPoller(lister, store, rev)
	p.MaxConcurrent = 2
	ar := newAsyncRun(2)

	// Cycle 1: start sha1.
	p.pollAsync(context.Background(), repos("o/r"), ar)
	waitFor(t, "sha1 started", func() bool { s, _, _ := rev.counts("o/r", 1, "sha1"); return s == 1 })

	// Cycle 2: supersede sha1 (sets superseded=true), keep sha1 inFlight on holdOld while sha2 starts.
	lister.set("o/r", []github.PullRequest{pr(1, "sha2")})
	p.pollAsync(context.Background(), repos("o/r"), ar)
	waitFor(t, "sha1 cancelled", func() bool { _, c, _ := rev.counts("o/r", 1, "sha1"); return c == 1 })
	waitFor(t, "sha2 started", func() bool { s, _, _ := rev.counts("o/r", 1, "sha2"); return s == 1 })

	// Cycle 3: pagination duplicate lists already-superseded sha1 alongside sha2.
	// Release holdOld during PR 2's lookup so sha1 leaves inFlight before dispatch visits sha1.
	sha1Key := headKey("o/r", pr(1, "sha1"))
	var releaseOnce sync.Once
	store.setOnReviewed(func(_ string, prNum int, _ string) {
		if prNum != 2 {
			return
		}
		releaseOnce.Do(func() { close(holdOld) })
		waitFor(t, "sha1 exited", func() bool { return !p.isInFlight(sha1Key) })
		// Unblock any buggy re-dispatch of sha1 so assertions fail fast instead of hanging.
		rev.mu.Lock()
		delete(rev.gates, sha1Key)
		rev.mu.Unlock()
	})
	lister.set("o/r", []github.PullRequest{pr(2, "other"), pr(1, "sha1"), pr(1, "sha2")})
	p.pollAsync(context.Background(), repos("o/r"), ar)

	close(rel2)
	ar.wg.Wait()

	started, cancelled, completed := rev.counts("o/r", 1, "sha1")
	if started != 1 || cancelled != 1 || completed != 0 {
		t.Fatalf("sha1 counts = (started=%d, cancelled=%d, completed=%d), want (1, 1, 0)", started, cancelled, completed)
	}
	if ok, _ := baseStore.Reviewed(context.Background(), "o/r", 1, "sha2"); !ok {
		t.Fatal("sha2 was not reviewed and recorded")
	}
}

func TestSupersededReviewReturningRateLimitPreservesBackoffWithoutFailing(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "sha1")}}}
	store, statuses := newStore(), &fakeStatuses{}
	rev := &rateLimitOnCancelReviewer{
		started:    make(chan struct{}),
		holdCancel: make(chan struct{}),
		err:        &github.RateLimitError{RetryAfter: 30 * time.Second},
	}

	p := newPoller(lister, store, rev)
	p.MaxConcurrent, p.MaxAttempts, p.Statuses = 1, 1, statuses
	ar := newAsyncRun(1)

	p.pollAsync(context.Background(), repos("o/r"), ar)
	select {
	case <-rev.started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sha1 to start")
	}

	lister.set("o/r", []github.PullRequest{pr(1, "sha2")})
	st1 := p.pollAsync(context.Background(), repos("o/r"), ar)

	close(rev.holdCancel)
	ar.wg.Wait()

	var st Stats
	ar.drainInto(&st)

	gotBackoff := max(st1.Backoff, st.Backoff)
	if gotBackoff != 30*time.Second {
		t.Fatalf("Backoff = %v, want 30s", gotBackoff)
	}
	if gotFailed := st1.Failed + st.Failed; gotFailed != 0 {
		t.Fatalf("Failed = %d, want 0", gotFailed)
	}
	if got := p.failureCount(headKey("o/r", pr(1, "sha1"))); got != 0 {
		t.Fatalf("sha1 failureCount = %d, want 0", got)
	}
	assertNoErrorStatus(t, statuses, "sha1")
	if ok, _ := store.Reviewed(context.Background(), "o/r", 1, "sha1"); ok {
		t.Fatal("superseded rate-limited sha1 was recorded in ledger")
	}
}
