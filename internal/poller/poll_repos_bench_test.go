package poller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

const (
	benchRepoCount      = 64
	benchRequestLatency = 5 * time.Millisecond
	benchRateLimitRepo  = "o/repo-20"
)

// pollBenchHarness serves 64 repositories over an in-process httptest.Server
// with a fixed per-request server latency so BenchmarkPollReposEndToEnd
// measures real Poller.PollOnce + github.Client.ListOpenPRs behavior without
// network noise (mid-walk rate-limit reqs/op varies slightly with goroutine
// scheduling).
type pollBenchHarness struct {
	srv             *httptest.Server
	hc              *http.Client
	repoList        []targets.Resolved
	store           *fakeStore
	payloads        map[string][]byte
	etags           map[string]string
	reqs            atomic.Int64
	hits200         atomic.Int64
	hits304         atomic.Int64
	rateLimitHits   atomic.Int64
	canceledInFly   atomic.Int64
	rateLimitActive atomic.Bool
}

func newPollBenchHarness(tb testing.TB, latency time.Duration) *pollBenchHarness {
	tb.Helper()
	h := &pollBenchHarness{
		repoList: make([]targets.Resolved, benchRepoCount),
		store:    newStore(),
		payloads: make(map[string][]byte, benchRepoCount),
		etags:    make(map[string]string, benchRepoCount),
	}
	for i := range benchRepoCount {
		name := fmt.Sprintf("o/repo-%02d", i+1)
		sha := fmt.Sprintf("sha-%02d", i+1)
		h.repoList[i] = targets.Resolved{FullName: name, Engine: "muse", Model: "m1"}
		h.payloads[name] = []byte(fmt.Sprintf(
			`[{"number":1,"title":"bench PR %02d","draft":false,"head":{"sha":%q},"base":{"ref":"main","sha":"base-00","repo":{"default_branch":"main"}},"user":{"login":"author"},"author_association":"MEMBER"}]`,
			i+1, sha,
		))
		h.etags[name] = fmt.Sprintf(`"etag-%s"`, name)
		if err := h.store.Record(context.Background(), ledger.Entry{
			Repo: name, PR: 1, HeadSHA: sha, ReviewID: "r1", Engine: "muse",
		}); err != nil {
			tb.Fatalf("seed fake store for %s: %v", name, err)
		}
	}

	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.reqs.Add(1)
		if latency > 0 {
			timer := time.NewTimer(latency)
			select {
			case <-timer.C:
			case <-r.Context().Done():
				timer.Stop()
				h.canceledInFly.Add(1)
				return
			}
		}

		repo := strings.TrimPrefix(r.URL.Path, "/repos/")
		repo = strings.TrimSuffix(repo, "/pulls")
		payload, ok := h.payloads[repo]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if h.rateLimitActive.Load() && repo == benchRateLimitRepo {
			h.rateLimitHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"secondary rate limit"}`))
			return
		}
		etag := h.etags[repo]
		if r.Header.Get("If-None-Match") == etag {
			h.hits304.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		h.hits200.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", etag)
		_, _ = w.Write(payload)
	}))

	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 32
	tr.MaxIdleConnsPerHost = 32
	h.hc = &http.Client{Transport: tr, Timeout: 30 * time.Second}
	tb.Cleanup(func() {
		tr.CloseIdleConnections()
		h.srv.Close()
	})
	return h
}

func (h *pollBenchHarness) newClient() *github.Client {
	return github.New(h.srv.URL, "bench-token", h.hc)
}

func (h *pollBenchHarness) resetCounters() {
	h.reqs.Store(0)
	h.hits200.Store(0)
	h.hits304.Store(0)
	h.rateLimitHits.Store(0)
	h.canceledInFly.Store(0)
}

// BenchmarkPollReposEndToEnd benchmarks Poller.PollOnce wired to the real
// github.Client.ListOpenPRs against an in-process httptest.Server with fixed
// 5ms per-request latency across 64 repositories.
func BenchmarkPollReposEndToEnd(b *testing.B) {
	ctx := context.Background()

	b.Run("serial_cold_64_repos", func(b *testing.B) {
		h := newPollBenchHarness(b, benchRequestLatency)
		p := newPoller(h.newClient(), h.store, &fakeReviewer{})
		p.PollConcurrency = 1

		b.ResetTimer()
		for range b.N {
			b.StopTimer()
			p.Lister = h.newClient()
			h.resetCounters()
			b.StartTimer()

			st := p.PollOnce(ctx, h.repoList)
			if st.Repos != benchRepoCount || st.RepoErrors != 0 || st.AlreadyReviewed != benchRepoCount {
				b.Fatalf("stats = %+v, want Repos=%d RepoErrors=0 AlreadyReviewed=%d", st, benchRepoCount, benchRepoCount)
			}
			if got := h.hits200.Load(); got != benchRepoCount {
				b.Fatalf("200 responses = %d, want %d", got, benchRepoCount)
			}
		}
	})

	b.Run("concurrent8_cold_64_repos", func(b *testing.B) {
		h := newPollBenchHarness(b, benchRequestLatency)
		p := newPoller(h.newClient(), h.store, &fakeReviewer{})
		p.PollConcurrency = DefaultPollConcurrency

		b.ResetTimer()
		for range b.N {
			b.StopTimer()
			p.Lister = h.newClient()
			h.resetCounters()
			b.StartTimer()

			st := p.PollOnce(ctx, h.repoList)
			if st.Repos != benchRepoCount || st.RepoErrors != 0 || st.AlreadyReviewed != benchRepoCount {
				b.Fatalf("stats = %+v, want Repos=%d RepoErrors=0 AlreadyReviewed=%d", st, benchRepoCount, benchRepoCount)
			}
			if got := h.hits200.Load(); got != benchRepoCount {
				b.Fatalf("200 responses = %d, want %d", got, benchRepoCount)
			}
		}
	})

	b.Run("concurrent8_etag304_64_repos", func(b *testing.B) {
		h := newPollBenchHarness(b, benchRequestLatency)
		client := h.newClient()
		p := newPoller(client, h.store, &fakeReviewer{})
		p.PollConcurrency = DefaultPollConcurrency

		// Warm the ETag cache across all 64 repositories before timing.
		warm := p.PollOnce(ctx, h.repoList)
		if warm.Repos != benchRepoCount || warm.RepoErrors != 0 || h.hits200.Load() != benchRepoCount {
			b.Fatalf("warmup stats = %+v hits200 = %d, want %d cold 200s", warm, h.hits200.Load(), benchRepoCount)
		}
		h.resetCounters()

		b.ResetTimer()
		for range b.N {
			st := p.PollOnce(ctx, h.repoList)
			if st.Repos != benchRepoCount || st.RepoErrors != 0 || st.AlreadyReviewed != benchRepoCount {
				b.Fatalf("stats = %+v, want Repos=%d RepoErrors=0 AlreadyReviewed=%d", st, benchRepoCount, benchRepoCount)
			}
		}
		b.StopTimer()
		want304 := int64(b.N) * benchRepoCount
		if got := h.hits304.Load(); got != want304 {
			b.Fatalf("304 responses = %d, want %d (200s=%d)", got, want304, h.hits200.Load())
		}
	})

	b.Run("concurrent8_midwalk_ratelimit_64_repos", func(b *testing.B) {
		h := newPollBenchHarness(b, benchRequestLatency)
		h.rateLimitActive.Store(true)
		p := newPoller(h.newClient(), h.store, &fakeReviewer{})
		p.PollConcurrency = DefaultPollConcurrency

		var totalReqs, totalAborted int64
		b.ResetTimer()
		for range b.N {
			b.StopTimer()
			p.Lister = h.newClient()
			h.resetCounters()
			b.StartTimer()

			st := p.PollOnce(ctx, h.repoList)
			if st.Backoff != time.Second {
				b.Fatalf("Backoff = %v, want 1s", st.Backoff)
			}
			if st.RepoErrors != 1 || st.Repos >= benchRepoCount {
				b.Fatalf("stats = %+v, want RepoErrors=1 and Repos<%d", st, benchRepoCount)
			}
			reqs := h.reqs.Load()
			if reqs >= benchRepoCount {
				b.Fatalf("reqs = %d, want <%d (walk did not abort early)", reqs, benchRepoCount)
			}
			totalReqs += reqs
			totalAborted += int64(benchRepoCount - st.Repos)
		}
		b.StopTimer()
		b.ReportMetric(float64(totalReqs)/float64(b.N), "reqs/op")
		b.ReportMetric(float64(totalAborted)/float64(b.N), "aborted/op")

		// Verify the next cycle recovers cleanly once the 429 clears.
		h.rateLimitActive.Store(false)
		h.resetCounters()
		retry := p.PollOnce(ctx, h.repoList)
		if retry.Repos != benchRepoCount || retry.RepoErrors != 0 || retry.Backoff != 0 || retry.AlreadyReviewed != benchRepoCount {
			b.Fatalf("next-cycle retry stats = %+v, want full recovery across %d repos", retry, benchRepoCount)
		}
	})
}

func TestPollReposBenchmarkHarnessETagAndMidWalkRetry(t *testing.T) {
	ctx := context.Background()
	h := newPollBenchHarness(t, 2*time.Millisecond)
	client := h.newClient()
	p := newPoller(client, h.store, &fakeReviewer{})
	p.PollConcurrency = DefaultPollConcurrency

	// Cycle 1: mid-walk 429 at repo #20 aborts early and surfaces Retry-After: 1s.
	h.rateLimitActive.Store(true)
	st := p.PollOnce(ctx, h.repoList)
	if st.Backoff != time.Second || st.RepoErrors != 1 || st.Repos >= benchRepoCount {
		t.Fatalf("rate-limited cycle stats = %+v, want Backoff=1s RepoErrors=1 Repos<%d", st, benchRepoCount)
	}
	if reqs := h.reqs.Load(); reqs >= benchRepoCount {
		t.Fatalf("rate-limited cycle sent %d requests, want <%d", reqs, benchRepoCount)
	}

	// Cycle 2: rate limit clears; next cycle completes all 64 repos (reusing ETags for earlier repos).
	h.rateLimitActive.Store(false)
	h.resetCounters()
	retry := p.PollOnce(ctx, h.repoList)
	if retry.Repos != benchRepoCount || retry.RepoErrors != 0 || retry.Backoff != 0 || retry.AlreadyReviewed != benchRepoCount {
		t.Fatalf("next-cycle retry stats = %+v, want full recovery", retry)
	}
	if h.hits304.Load() == 0 {
		t.Error("expected at least some 304 ETag hits on retry for repos fetched before repo #20")
	}

	// Cycle 3: warm steady state hits 304 for every repository.
	h.resetCounters()
	warm := p.PollOnce(ctx, h.repoList)
	if warm.Repos != benchRepoCount || warm.RepoErrors != 0 || h.hits304.Load() != benchRepoCount || h.hits200.Load() != 0 {
		t.Fatalf("warm cycle stats=%+v hits304=%d hits200=%d, want 64 304s", warm, h.hits304.Load(), h.hits200.Load())
	}
}
