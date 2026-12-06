package poller

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
)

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

func TestPollReposConcurrentRateLimitHarvestsMaxBackoff(t *testing.T) {
	aEntered := make(chan struct{})
	bEntered := make(chan struct{})
	cDone := make(chan struct{})
	lister := funcLister(func(_ context.Context, repo string) ([]github.PullRequest, error) {
		switch repo {
		case "o/a":
			close(aEntered)
			<-bEntered
			<-cDone
			return nil, &github.RateLimitError{RetryAfter: 10 * time.Second}
		case "o/b":
			close(bEntered)
			<-aEntered
			<-cDone
			return nil, &github.RateLimitError{RetryAfter: 60 * time.Second}
		default:
			defer close(cDone)
			return []github.PullRequest{pr(3, "sha-c")}, nil
		}
	})

	var logBuf bytes.Buffer
	var logMu sync.Mutex
	rev := &fakeReviewer{}
	p := newPoller(lister, newStore(), rev)
	p.PollConcurrency = 3
	p.Log = slog.New(slog.NewTextHandler(lockedWriter{&logMu, &logBuf}, nil))

	st := p.PollOnce(context.Background(), repos("o/a", "o/b", "o/c"))
	if st.Backoff != 60*time.Second {
		t.Errorf("Backoff = %v, want 60s", st.Backoff)
	}
	if st.Reviewed != 0 || len(rev.jobs) != 0 {
		t.Errorf("dispatched o/c after rate limit: stats=%+v jobs=%+v", st, rev.jobs)
	}
	if st.Repos != 2 || st.RepoErrors != 2 {
		t.Errorf("stats = %+v, want Repos=2 RepoErrors=2", st)
	}
	logMu.Lock()
	logs := logBuf.String()
	logMu.Unlock()
	if !strings.Contains(logs, "repo=o/a") || !strings.Contains(logs, "repo=o/b") {
		t.Errorf("expected both o/a and o/b rate-limit errors in logs:\n%s", logs)
	}
}

func TestPollReposAsyncHarvestsMaxBackoffWhenBackgroundBackoffArrives(t *testing.T) {
	aEntered := make(chan struct{})
	bEntered := make(chan struct{})
	ar := newAsyncRun(1)
	lister := funcLister(func(_ context.Context, repo string) ([]github.PullRequest, error) {
		switch repo {
		case "o/a":
			close(aEntered)
			<-bEntered
			ar.noteBackoff(5*time.Second, time.Now())
			return []github.PullRequest{pr(1, "sha-a")}, nil
		case "o/b":
			close(bEntered)
			<-aEntered
			return nil, &github.RateLimitError{RetryAfter: 60 * time.Second}
		default:
			return nil, nil
		}
	})

	rev := &fakeReviewer{}
	p := newPoller(lister, newStore(), rev)
	p.PollConcurrency = 2

	st := p.pollAsync(context.Background(), repos("o/a", "o/b"), ar)
	ar.wg.Wait()
	if st.Backoff != 60*time.Second {
		t.Errorf("Backoff = %v, want 60s", st.Backoff)
	}
	if st.Dispatched != 0 || len(rev.jobs) != 0 {
		t.Errorf("dispatched work while backing off: stats=%+v jobs=%+v", st, rev.jobs)
	}
	if st.Repos != 1 || st.RepoErrors != 1 {
		t.Errorf("stats = %+v, want Repos=1 RepoErrors=1", st)
	}
}

func TestPollReposZeroRetryAfterRateLimitStopsSubsequentDispatch(t *testing.T) {
	t.Run("serial stops before next repo", func(t *testing.T) {
		var bCalled atomic.Bool
		lister := funcLister(func(_ context.Context, repo string) ([]github.PullRequest, error) {
			if repo == "o/a" {
				return nil, &github.RateLimitError{RetryAfter: 0}
			}
			bCalled.Store(true)
			return []github.PullRequest{pr(2, "sha-b")}, nil
		})
		rev := &fakeReviewer{}
		p := newPoller(lister, newStore(), rev)
		p.PollConcurrency = 1

		st := p.PollOnce(context.Background(), repos("o/a", "o/b"))
		if st.Reviewed != 0 || len(rev.jobs) != 0 {
			t.Errorf("dispatched o/b after zero RetryAfter rate limit: stats=%+v jobs=%+v", st, rev.jobs)
		}
		if st.RepoErrors != 1 || st.Repos != 1 {
			t.Errorf("stats = %+v, want Repos=1 RepoErrors=1", st)
		}
		if bCalled.Load() {
			t.Error("serial walk listed o/b after o/a hit a zero RetryAfter rate limit")
		}
	})

	t.Run("concurrent stops dispatch and harvests remaining rate limits", func(t *testing.T) {
		aEntered := make(chan struct{})
		bDone := make(chan struct{})
		cDone := make(chan struct{})
		lister := funcLister(func(_ context.Context, repo string) ([]github.PullRequest, error) {
			switch repo {
			case "o/a":
				close(aEntered)
				<-bDone
				<-cDone
				return nil, &github.RateLimitError{RetryAfter: 0}
			case "o/b":
				<-aEntered
				defer close(bDone)
				return []github.PullRequest{pr(2, "sha-b")}, nil
			default:
				<-aEntered
				defer close(cDone)
				return nil, &github.RateLimitError{RetryAfter: 30 * time.Second}
			}
		})
		rev := &fakeReviewer{}
		p := newPoller(lister, newStore(), rev)
		p.PollConcurrency = 3

		st := p.PollOnce(context.Background(), repos("o/a", "o/b", "o/c"))
		if st.Reviewed != 0 || len(rev.jobs) != 0 {
			t.Errorf("dispatched o/b after zero RetryAfter rate limit: stats=%+v jobs=%+v", st, rev.jobs)
		}
		if st.Backoff != 30*time.Second {
			t.Errorf("Backoff = %v, want 30s harvested from o/c", st.Backoff)
		}
		if st.RepoErrors != 2 || st.Repos != 2 {
			t.Errorf("stats = %+v, want Repos=2 RepoErrors=2", st)
		}
	})
}
