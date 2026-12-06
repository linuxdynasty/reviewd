package poller

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
)

type funcLister func(ctx context.Context, repo string) ([]github.PullRequest, error)

func (f funcLister) ListOpenPRs(ctx context.Context, repo string) ([]github.PullRequest, error) {
	return f(ctx, repo)
}

func TestPollReposFetchesConcurrentlyUpToLimit(t *testing.T) {
	const wantPeak = 3
	var inFlight, peak atomic.Int32
	reached := make(chan struct{})
	var once sync.Once

	lister := funcLister(func(ctx context.Context, repo string) ([]github.PullRequest, error) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		if cur >= wantPeak {
			once.Do(func() { close(reached) })
		}
		select {
		case <-reached:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
			return nil, fmt.Errorf("timed out waiting for %d concurrent fetches (saw %d)", wantPeak, peak.Load())
		}
		return []github.PullRequest{pr(1, "sha-"+repo)}, nil
	})

	rev := &fakeReviewer{}
	p := newPoller(lister, newStore(), rev)
	p.PollConcurrency = wantPeak

	names := make([]string, 10)
	for i := range names {
		names[i] = fmt.Sprintf("o/r%d", i)
	}
	st := p.PollOnce(context.Background(), repos(names...))
	if st.RepoErrors != 0 || st.Repos != 10 || st.Reviewed != 10 {
		t.Fatalf("stats = %+v, want Repos=10 Reviewed=10 RepoErrors=0", st)
	}
	if got := peak.Load(); got != wantPeak {
		t.Errorf("peak concurrent fetches = %d, want %d", got, wantPeak)
	}
}

func TestPollReposDefaultConcurrencyIsBounded(t *testing.T) {
	var inFlight, peak atomic.Int32
	reached := make(chan struct{})
	var once sync.Once

	lister := funcLister(func(ctx context.Context, repo string) ([]github.PullRequest, error) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		if int(cur) >= DefaultPollConcurrency {
			once.Do(func() { close(reached) })
		}
		select {
		case <-reached:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
			return nil, fmt.Errorf("timed out waiting for default concurrency %d (saw %d)", DefaultPollConcurrency, peak.Load())
		}
		return nil, nil
	})

	p := newPoller(lister, newStore(), &fakeReviewer{})
	names := make([]string, DefaultPollConcurrency+4)
	for i := range names {
		names[i] = fmt.Sprintf("o/r%d", i)
	}
	st := p.PollOnce(context.Background(), repos(names...))
	if st.RepoErrors != 0 || st.Repos != len(names) {
		t.Fatalf("stats = %+v, want Repos=%d RepoErrors=0", st, len(names))
	}
	if got := int(peak.Load()); got != DefaultPollConcurrency {
		t.Errorf("peak concurrent fetches = %d, want DefaultPollConcurrency=%d", got, DefaultPollConcurrency)
	}
}

func TestPollReposProcessesDispatchInTargetOrder(t *testing.T) {
	// o/b and o/c finish immediately; o/a waits until both have returned.
	// Dispatch must still visit o/a, o/b, o/c in deterministic target order.
	var fastDone atomic.Int32
	releaseA := make(chan struct{})

	lister := funcLister(func(ctx context.Context, repo string) ([]github.PullRequest, error) {
		if repo == "o/a" {
			select {
			case <-releaseA:
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
				return nil, fmt.Errorf("timed out waiting for o/b and o/c")
			}
			return []github.PullRequest{pr(1, "sha-a")}, nil
		}
		if fastDone.Add(1) == 2 {
			close(releaseA)
		}
		if repo == "o/b" {
			return []github.PullRequest{pr(2, "sha-b")}, nil
		}
		return []github.PullRequest{pr(3, "sha-c")}, nil
	})

	rev := &fakeReviewer{}
	p := newPoller(lister, newStore(), rev)
	p.PollConcurrency = 3
	p.MaxConcurrent = 1

	st := p.PollOnce(context.Background(), repos("o/a", "o/b", "o/c"))
	if st.Reviewed != 3 || st.RepoErrors != 0 {
		t.Fatalf("stats = %+v, want 3 reviewed", st)
	}
	if len(rev.jobs) != 3 || rev.jobs[0].Repo != "o/a" || rev.jobs[1].Repo != "o/b" || rev.jobs[2].Repo != "o/c" {
		t.Errorf("dispatch order = %+v, want [o/a o/b o/c]", rev.jobs)
	}
}

func TestPollReposRateLimitCancelsInFlightAndStopsQueuedRepos(t *testing.T) {
	r0Entered := make(chan struct{})
	r2Entered := make(chan struct{})
	var r0Cancelled atomic.Bool
	var mu sync.Mutex
	called := map[string]bool{}

	lister := funcLister(func(ctx context.Context, repo string) ([]github.PullRequest, error) {
		mu.Lock()
		called[repo] = true
		mu.Unlock()
		switch repo {
		case "o/r0":
			close(r0Entered)
			<-ctx.Done()
			r0Cancelled.Store(true)
			return nil, fmt.Errorf("github: GET /repos/o/r0/pulls: %w", ctx.Err())
		case "o/r1":
			for _, ch := range []chan struct{}{r0Entered, r2Entered} {
				select {
				case <-ch:
				case <-time.After(2 * time.Second):
					return nil, fmt.Errorf("sibling workers never started")
				}
			}
			return nil, &github.RateLimitError{RetryAfter: 45 * time.Second}
		case "o/r2":
			// Hold this worker slot until the rate limit cancels fetchCtx, then
			// return a PR as if the response arrived just as cancellation fired.
			close(r2Entered)
			<-ctx.Done()
			return []github.PullRequest{pr(2, "sha-2")}, nil
		default:
			return []github.PullRequest{pr(9, "sha-9")}, nil
		}
	})

	rev := &fakeReviewer{}
	p := newPoller(lister, newStore(), rev)
	p.PollConcurrency = 3

	st := p.PollOnce(context.Background(), repos("o/r0", "o/r1", "o/r2", "o/r3", "o/r4", "o/r5"))
	if st.Backoff != 45*time.Second {
		t.Errorf("Backoff = %v, want 45s", st.Backoff)
	}
	if !r0Cancelled.Load() {
		t.Error("in-flight sibling fetch o/r0 was not cancelled on rate limit")
	}
	if st.Reviewed != 0 || len(rev.jobs) != 0 {
		t.Errorf("dispatched PRs after rate-limited repo: stats=%+v jobs=%+v", st, rev.jobs)
	}
	if st.RepoErrors != 1 {
		t.Errorf("RepoErrors = %d, want 1 (rate-limit-aborted sibling must not count as extra repo error)", st.RepoErrors)
	}
	if st.Repos != 1 {
		t.Errorf("Repos = %d, want 1", st.Repos)
	}
	for _, skipped := range []string{"o/r3", "o/r4", "o/r5"} {
		if called[skipped] {
			t.Errorf("queued repo %s was fetched after rate limit", skipped)
		}
	}
}

func TestPollReposRateLimitPreservesEarlierReposAndHandlesTransient(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{name: "github rate limit", err: &github.RateLimitError{RetryAfter: 20 * time.Second}},
		{name: "engine transient", err: &engine.TransientError{RetryAfter: 20 * time.Second}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			aDone := make(chan struct{})
			lister := funcLister(func(_ context.Context, repo string) ([]github.PullRequest, error) {
				switch repo {
				case "o/a":
					defer close(aDone)
					return []github.PullRequest{pr(1, "sha-a")}, nil
				case "o/b":
					<-aDone
					return nil, tc.err
				case "o/c":
					return []github.PullRequest{pr(3, "sha-c")}, nil
				default:
					return nil, nil
				}
			})
			rev := &fakeReviewer{}
			p := newPoller(lister, newStore(), rev)
			p.PollConcurrency = 3

			st := p.PollOnce(context.Background(), repos("o/a", "o/b", "o/c"))
			if st.Backoff != 20*time.Second {
				t.Errorf("Backoff = %v, want 20s", st.Backoff)
			}
			if st.Reviewed != 1 || len(rev.jobs) != 1 || rev.jobs[0].Repo != "o/a" {
				t.Errorf("jobs = %+v stats = %+v, want only o/a reviewed", rev.jobs, st)
			}
			if st.Repos != 2 || st.RepoErrors != 1 {
				t.Errorf("stats = %+v, want Repos=2 RepoErrors=1", st)
			}
		})
	}
}

func TestPollReposParentCancelStopsInFlightFetches(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var entered atomic.Int32
	lister := funcLister(func(fctx context.Context, _ string) ([]github.PullRequest, error) {
		if entered.Add(1) == 2 {
			cancel()
		}
		<-fctx.Done()
		return nil, fctx.Err()
	})
	rev := &fakeReviewer{}
	p := newPoller(lister, newStore(), rev)
	p.PollConcurrency = 4

	st := p.PollOnce(ctx, repos("o/a", "o/b", "o/c", "o/d"))
	if st.Reviewed != 0 || len(rev.jobs) != 0 {
		t.Errorf("stats = %+v jobs = %+v, want no reviews after cancellation", st, rev.jobs)
	}
}

func TestPollReposSerialFastPathForZeroOneOrConcurrencyOne(t *testing.T) {
	t.Run("zero repos", func(t *testing.T) {
		called := 0
		lister := funcLister(func(_ context.Context, _ string) ([]github.PullRequest, error) {
			called++
			return nil, nil
		})
		p := newPoller(lister, newStore(), &fakeReviewer{})
		st := p.PollOnce(context.Background(), nil)
		if called != 0 || st.Repos != 0 {
			t.Fatalf("called=%d stats=%+v, want 0", called, st)
		}
	})

	t.Run("concurrency 1 stays strictly serial", func(t *testing.T) {
		var inFlight, peak atomic.Int32
		var order []string
		lister := funcLister(func(_ context.Context, repo string) ([]github.PullRequest, error) {
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			if cur > peak.Load() {
				peak.Store(cur)
			}
			order = append(order, repo)
			return []github.PullRequest{pr(1, "s-"+repo)}, nil
		})
		p := newPoller(lister, newStore(), &fakeReviewer{})
		p.PollConcurrency = 1

		st := p.PollOnce(context.Background(), repos("o/a", "o/b", "o/c"))
		if peak.Load() != 1 {
			t.Errorf("peak = %d, want 1 when PollConcurrency=1", peak.Load())
		}
		if st.Repos != 3 || st.Reviewed != 3 {
			t.Errorf("stats = %+v, want Repos=3 Reviewed=3", st)
		}
		if len(order) != 3 || order[0] != "o/a" || order[1] != "o/b" || order[2] != "o/c" {
			t.Errorf("order = %v, want [o/a o/b o/c]", order)
		}
	})
}
