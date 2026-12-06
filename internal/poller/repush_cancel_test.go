package poller

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

// ctxGateReviewer is a context-aware fake reviewer keyed by headKey. Blocked
// heads wait until their release channel closes or ctx is cancelled.
type ctxGateReviewer struct {
	mu              sync.Mutex
	gates           map[string]chan struct{}
	holdAfterCancel map[string]chan struct{}
	ignoreCancel    map[string]bool
	started         map[string]int
	cancelled       map[string]int
	completed       map[string]int
	cancelAt        map[string]time.Time
	inflight        int
}

func newCtxGateReviewer() *ctxGateReviewer {
	return &ctxGateReviewer{
		gates: map[string]chan struct{}{}, holdAfterCancel: map[string]chan struct{}{},
		ignoreCancel: map[string]bool{}, started: map[string]int{},
		cancelled: map[string]int{}, completed: map[string]int{}, cancelAt: map[string]time.Time{},
	}
}

func (g *ctxGateReviewer) block(repo string, prNum int, sha string) chan struct{} {
	ch := make(chan struct{})
	g.mu.Lock()
	g.gates[headKey(repo, pr(prNum, sha))] = ch
	g.mu.Unlock()
	return ch
}

func (g *ctxGateReviewer) holdCancel(repo string, prNum int, sha string) chan struct{} {
	ch := make(chan struct{})
	g.mu.Lock()
	g.holdAfterCancel[headKey(repo, pr(prNum, sha))] = ch
	g.mu.Unlock()
	return ch
}

func (g *ctxGateReviewer) Review(ctx context.Context, j Job) (Result, error) {
	key := headKey(j.Repo, j.PR)
	g.mu.Lock()
	g.started[key]++
	g.inflight++
	ch, hold, ignore := g.gates[key], g.holdAfterCancel[key], g.ignoreCancel[key]
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.inflight--
		g.mu.Unlock()
	}()
	if ch != nil {
		select {
		case <-ch:
		case <-ctx.Done():
			g.mu.Lock()
			g.cancelled[key]++
			g.cancelAt[key] = time.Now()
			g.mu.Unlock()
			if hold != nil {
				<-hold
			}
			if ignore {
				g.mu.Lock()
				g.completed[key]++
				g.mu.Unlock()
				return Result{ReviewID: "77"}, nil
			}
			return Result{}, ctx.Err()
		}
	}
	g.mu.Lock()
	g.completed[key]++
	g.mu.Unlock()
	return Result{ReviewID: "100"}, nil
}

func (g *ctxGateReviewer) counts(repo string, prNum int, sha string) (started, cancelled, completed int) {
	key := headKey(repo, pr(prNum, sha))
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.started[key], g.cancelled[key], g.completed[key]
}

func (g *ctxGateReviewer) currentInFlight() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.inflight
}

// ctxCheckingStore fails Record when ctx is cancelled, mirroring SQLite ExecContext.
type ctxCheckingStore struct{ *fakeStore }

func (s *ctxCheckingStore) Record(ctx context.Context, e ledger.Entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.fakeStore.Record(ctx, e)
}

func assertNoErrorStatus(t *testing.T, statuses *fakeStatuses, sha string) {
	t.Helper()
	statuses.mu.Lock()
	defer statuses.mu.Unlock()
	for _, call := range statuses.calls {
		if call.sha == sha && call.status.State == "error" {
			t.Fatalf("unexpected error status on superseded %s: %+v", sha, call)
		}
	}
}

func TestRepushCancelsInFlightReviewImmediatelyAndSchedulesNewHead(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "sha1")}}}
	store, rev, statuses := newStore(), newCtxGateReviewer(), &fakeStatuses{}
	rev.block("o/r", 1, "sha1") // never manually released; must exit via cancel

	var logMu, statsMu sync.Mutex
	var logBuf bytes.Buffer
	var totalFailed int
	p := newPoller(lister, store, rev)
	p.MaxConcurrent, p.Statuses = 1, statuses
	p.Log = slog.New(slog.NewTextHandler(lockedWriter{&logMu, &logBuf}, nil))
	p.OnCycle = func(st Stats) {
		statsMu.Lock()
		totalFailed += st.Failed
		statsMu.Unlock()
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	resolve := func(context.Context) ([]targets.Resolved, error) { return repos("o/r"), nil }
	go func() { defer close(done); p.Run(ctx, resolve, 10*time.Millisecond, 10) }()

	waitFor(t, "sha1 started", func() bool { s, _, _ := rev.counts("o/r", 1, "sha1"); return s == 1 })
	lister.set("o/r", []github.PullRequest{pr(1, "sha2")})
	waitFor(t, "sha1 cancelled on repush", func() bool { _, c, _ := rev.counts("o/r", 1, "sha1"); return c == 1 })
	waitFor(t, "sha2 recorded", func() bool { ok, _ := store.Reviewed(context.Background(), "o/r", 1, "sha2"); return ok })

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not exit after cancel")
	}

	if ok, _ := store.Reviewed(context.Background(), "o/r", 1, "sha1"); ok {
		t.Error("superseded sha1 was recorded in the ledger")
	}
	if _, _, comp := rev.counts("o/r", 1, "sha1"); comp != 0 {
		t.Errorf("sha1 completions = %d, want 0", comp)
	}
	if got := p.failureCount(headKey("o/r", pr(1, "sha1"))); got != 0 {
		t.Errorf("sha1 failureCount = %d, want 0", got)
	}
	statsMu.Lock()
	failed := totalFailed
	statsMu.Unlock()
	if failed != 0 {
		t.Errorf("Stats.Failed = %d, want 0", failed)
	}
	assertNoErrorStatus(t, statuses, "sha1")

	logMu.Lock()
	logs := logBuf.String()
	logMu.Unlock()
	if !strings.Contains(logs, "cancelling superseded in-flight review") || !strings.Contains(logs, "in-flight review cancelled by newer push") {
		t.Errorf("missing expected cancel logs:\n%s", logs)
	}
}

func TestRepushCancellationDoesNotBurnMaxAttemptsOrPublishErrorStatus(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "sha1")}}}
	store, rev, statuses := newStore(), newCtxGateReviewer(), &fakeStatuses{}
	rev.block("o/r", 1, "sha1")
	rel2 := rev.block("o/r", 1, "sha2")

	p := newPoller(lister, store, rev)
	p.MaxConcurrent, p.MaxAttempts, p.Statuses = 1, 1, statuses
	ar := newAsyncRun(1)

	p.pollAsync(context.Background(), repos("o/r"), ar)
	waitFor(t, "sha1 started", func() bool { s, _, _ := rev.counts("o/r", 1, "sha1"); return s == 1 })

	// Pagination duplicate containing both old and new SHA still cancels sha1.
	lister.set("o/r", []github.PullRequest{pr(1, "sha1"), pr(1, "sha2")})
	p.pollAsync(context.Background(), repos("o/r"), ar)
	waitFor(t, "sha1 exited", func() bool { return !p.isInFlight(headKey("o/r", pr(1, "sha1"))) })

	if got := p.failureCount(headKey("o/r", pr(1, "sha1"))); got != 0 {
		t.Fatalf("sha1 failureCount = %d, want 0", got)
	}
	assertNoErrorStatus(t, statuses, "sha1")

	// Reverting back to sha1 must review it instead of giving up.
	close(rel2)
	ar.wg.Wait()
	rev.mu.Lock()
	delete(rev.gates, headKey("o/r", pr(1, "sha1")))
	rev.mu.Unlock()
	lister.set("o/r", []github.PullRequest{pr(1, "sha1")})
	st := p.pollAsync(context.Background(), repos("o/r"), ar)
	ar.wg.Wait()
	if st.GivenUp != 0 || st.Dispatched != 1 {
		t.Fatalf("reverted sha1 stats = %+v, want Dispatched=1 GivenUp=0", st)
	}
	if ok, _ := store.Reviewed(context.Background(), "o/r", 1, "sha1"); !ok {
		t.Fatal("reverted sha1 was not reviewed and recorded")
	}
}

func TestRepushCancelsInFlightEvenWhenNewHeadIsDraftOrWaitingForChecks(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*Poller)
		newPR func() github.PullRequest
	}{
		{"draft", func(p *Poller) { p.SkipDrafts = true }, func() github.PullRequest { d := pr(1, "sha2"); d.Draft = true; return d }},
		{"waiting for checks", func(p *Poller) { p.WaitForChecks, p.Checks = true, &queueChecks{pending: "sha2"} }, func() github.PullRequest { return pr(1, "sha2") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lister := &dynamicLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "sha1"), pr(2, "shaB")}}}
			store, rev := newStore(), newCtxGateReviewer()
			rev.block("o/r", 1, "sha1")
			p := newPoller(lister, store, rev)
			p.MaxConcurrent = 1
			tc.setup(p)
			ar := newAsyncRun(1)

			p.pollAsync(context.Background(), repos("o/r"), ar)
			waitFor(t, "PR 1 sha1 started", func() bool { s, _, _ := rev.counts("o/r", 1, "sha1"); return s == 1 })

			lister.set("o/r", []github.PullRequest{tc.newPR(), pr(2, "shaB")})
			p.pollAsync(context.Background(), repos("o/r"), ar)
			waitFor(t, "sha1 cancelled", func() bool { _, c, _ := rev.counts("o/r", 1, "sha1"); return c == 1 })
			waitFor(t, "slot freed", func() bool { return len(ar.slots) == 0 })

			p.pollAsync(context.Background(), repos("o/r"), ar)
			ar.wg.Wait()
			if ok, _ := store.Reviewed(context.Background(), "o/r", 2, "shaB"); !ok {
				t.Fatal("PR 2 was not reviewed after PR 1's slot was freed")
			}
		})
	}
}

func TestRepushCancellationDoesNotAffectOtherPRsOrOtherRepos(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{
		"o/a": {pr(1, "sha1"), pr(2, "sha2")},
		"o/b": {pr(1, "sha1")},
	}}
	store, rev := newStore(), newCtxGateReviewer()
	rev.block("o/a", 1, "sha1")
	relA2, relB1 := rev.block("o/a", 2, "sha2"), rev.block("o/b", 1, "sha1")

	p := newPoller(lister, store, rev)
	p.MaxConcurrent = 3
	ar := newAsyncRun(3)

	p.pollAsync(context.Background(), repos("o/a", "o/b"), ar)
	waitFor(t, "all three in flight", func() bool { return rev.currentInFlight() == 3 })

	// Repush ONLY o/a#1 using mixed-case repo name to verify case-insensitivity.
	lister.set("O/A", []github.PullRequest{pr(1, "sha1b"), pr(2, "sha2")})
	p.pollAsync(context.Background(), repos("O/A", "o/b"), ar)

	waitFor(t, "o/a#1@sha1 cancelled", func() bool { _, c, _ := rev.counts("o/a", 1, "sha1"); return c == 1 })
	if _, c, _ := rev.counts("o/a", 2, "sha2"); c != 0 {
		t.Fatal("unrelated o/a#2@sha2 was cancelled")
	}
	if _, c, _ := rev.counts("o/b", 1, "sha1"); c != 0 {
		t.Fatal("same PR number in different repo o/b#1@sha1 was cancelled")
	}

	close(relA2)
	close(relB1)
	ar.wg.Wait()
	for _, w := range []struct {
		repo string
		num  int
		sha  string
	}{{"o/a", 2, "sha2"}, {"o/b", 1, "sha1"}} {
		if ok, _ := store.Reviewed(context.Background(), w.repo, w.num, w.sha); !ok {
			t.Errorf("%s#%d@%s was not recorded", w.repo, w.num, w.sha)
		}
	}
}

func TestTransientListingErrorMissingPROrEmptySHADoNotCancelInFlightReview(t *testing.T) {
	lister := &errLister{dynamicLister: dynamicLister{prs: map[string][]github.PullRequest{"o/a": {pr(1, "sha1")}}}}
	store, rev := newStore(), newCtxGateReviewer()
	rel1 := rev.block("o/a", 1, "sha1")

	p := newPoller(lister, store, rev)
	p.MaxConcurrent = 2
	ar := newAsyncRun(2)

	p.pollAsync(context.Background(), repos("o/a"), ar)
	waitFor(t, "sha1 in flight", func() bool { return rev.currentInFlight() == 1 })

	lister.fail("o/a", errors.New("500 internal server error"))
	if st := p.pollAsync(context.Background(), repos("o/a"), ar); st.RepoErrors != 1 {
		t.Fatalf("RepoErrors = %d, want 1", st.RepoErrors)
	}
	lister.fail("o/a", nil)
	lister.set("o/a", nil) // closed/missing
	p.pollAsync(context.Background(), repos("o/a"), ar)
	lister.set("o/a", []github.PullRequest{pr(1, "")}) // malformed empty SHA
	p.pollAsync(context.Background(), repos("o/a"), ar)

	if _, c, _ := rev.counts("o/a", 1, "sha1"); c != 0 {
		t.Fatal("in-flight review was cancelled without a valid newer SHA")
	}
	close(rel1)
	ar.wg.Wait()
	if ok, _ := store.Reviewed(context.Background(), "o/a", 1, "sha1"); !ok {
		t.Fatal("in-flight review did not complete and record")
	}
}

func TestRepushRaceWithConcurrentSlotKeepsNewHeadTrackedAcrossOldCleanup(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "sha1")}}}
	store, rev := newStore(), newCtxGateReviewer()
	rev.block("o/r", 1, "sha1")
	holdOld := rev.holdCancel("o/r", 1, "sha1")
	rev.block("o/r", 1, "sha2")

	var logMu sync.Mutex
	var logBuf bytes.Buffer
	p := newPoller(lister, store, rev)
	p.MaxConcurrent = 2
	p.Log = slog.New(slog.NewTextHandler(lockedWriter{&logMu, &logBuf}, nil))
	ar := newAsyncRun(2)

	p.pollAsync(context.Background(), repos("o/r"), ar)
	waitFor(t, "sha1 started", func() bool { s, _, _ := rev.counts("o/r", 1, "sha1"); return s == 1 })

	lister.set("o/r", []github.PullRequest{pr(1, "sha2")})
	p.pollAsync(context.Background(), repos("o/r"), ar)
	waitFor(t, "sha1 noticed cancel", func() bool { _, c, _ := rev.counts("o/r", 1, "sha1"); return c == 1 })
	waitFor(t, "sha2 started on slot 2", func() bool { s, _, _ := rev.counts("o/r", 1, "sha2"); return s == 1 })
	if got := p.InFlightCount(); got != 2 {
		t.Fatalf("InFlightCount() = %d, want 2", got)
	}

	// Another poll while sha1 is cleaning up must neither re-cancel sha1 nor duplicate sha2.
	if st := p.pollAsync(context.Background(), repos("o/r"), ar); st.InFlight != 1 {
		t.Fatalf("InFlight = %d, want 1", st.InFlight)
	}
	logMu.Lock()
	cancelLogs := strings.Count(logBuf.String(), "cancelling superseded in-flight review")
	logMu.Unlock()
	if cancelLogs != 1 {
		t.Fatalf("cancel logs = %d, want 1 (must cancel each entry once)", cancelLogs)
	}

	close(holdOld)
	waitFor(t, "sha1 exited", func() bool { return p.InFlightCount() == 1 })

	lister.set("o/r", []github.PullRequest{pr(1, "sha3")})
	p.pollAsync(context.Background(), repos("o/r"), ar)
	waitFor(t, "sha2 cancelled by sha3", func() bool { _, c, _ := rev.counts("o/r", 1, "sha2"); return c == 1 })
	ar.wg.Wait()

	if got := p.InFlightCount(); got != 0 {
		t.Fatalf("InFlightCount() after exit = %d, want 0", got)
	}
	if ok, _ := store.Reviewed(context.Background(), "o/r", 1, "sha3"); !ok {
		t.Fatal("sha3 was not reviewed and recorded")
	}
}

func TestLateRepushAfterPostStillRecordsPostedReview(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "sha1")}}}
	baseStore, rev := newStore(), newCtxGateReviewer()
	store := &ctxCheckingStore{fakeStore: baseStore}
	statuses := &ctxCheckingStatuses{}
	rev.block("o/r", 1, "sha1")
	rev.ignoreCancel[headKey("o/r", pr(1, "sha1"))] = true

	p := newPoller(lister, store, rev)
	p.MaxConcurrent, p.Statuses = 1, statuses
	ar := newAsyncRun(1)

	p.pollAsync(context.Background(), repos("o/r"), ar)
	waitFor(t, "sha1 started", func() bool { s, _, _ := rev.counts("o/r", 1, "sha1"); return s == 1 })

	lister.set("o/r", []github.PullRequest{pr(1, "sha2")})
	st1 := p.pollAsync(context.Background(), repos("o/r"), ar)
	ar.wg.Wait()

	st2 := p.pollAsync(context.Background(), repos("o/r"), ar)
	ar.wg.Wait()
	if st1.RecordErrors+st2.RecordErrors != 0 {
		t.Fatalf("RecordErrors = %d + %d, want 0", st1.RecordErrors, st2.RecordErrors)
	}
	if ok, _ := baseStore.Reviewed(context.Background(), "o/r", 1, "sha1"); !ok {
		t.Fatal("already-posted sha1 review was not recorded in ledger")
	}
	statuses.mu.Lock()
	var sawOutcome bool
	for _, call := range statuses.calls {
		if call.ctxErr != nil {
			t.Errorf("status %s on %s received cancelled ctx: %v", call.state, call.sha, call.ctxErr)
		}
		if call.sha == "sha1" && call.state == "success" {
			sawOutcome = true
		}
	}
	statuses.mu.Unlock()
	if !sawOutcome {
		t.Fatal("missing success commit status for already-posted sha1")
	}
}

func TestPreSupersededReviewSkipsReviewerAndPendingStatus(t *testing.T) {
	rev, statuses := &fakeReviewer{}, &fakeStatuses{}
	p := newPoller(&fakeLister{}, newStore(), rev)
	p.Statuses = statuses
	entry := &inFlightReview{repoKey: "o/r", prNumber: 1, headSHA: "sha1"}
	entry.superseded.Store(true)

	c := &cycle{seen: map[string]bool{}}
	if rl := p.review(context.Background(), context.Background(), Job{Repo: "o/r", PR: pr(1, "sha1")}, c, entry); rl {
		t.Fatal("rateLimited = true, want false")
	}
	if len(rev.jobs) != 0 {
		t.Fatalf("reviewer called %d times, want 0", len(rev.jobs))
	}
	statuses.mu.Lock()
	defer statuses.mu.Unlock()
	if len(statuses.calls) != 0 {
		t.Fatalf("status calls = %d, want 0", len(statuses.calls))
	}
}

func TestRepushCancellationLatencyMeasurement(t *testing.T) {
	lister := &dynamicLister{prs: map[string][]github.PullRequest{"o/r": {pr(1, "sha1")}}}
	store, rev := newStore(), newCtxGateReviewer()
	rel1 := rev.block("o/r", 1, "sha1")
	timer := time.AfterFunc(time.Second, func() { close(rel1) })
	defer timer.Stop()

	p := newPoller(lister, store, rev)
	p.MaxConcurrent = 1
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	resolve := func(context.Context) ([]targets.Resolved, error) { return repos("o/r"), nil }
	go func() { defer close(done); p.Run(ctx, resolve, 10*time.Millisecond, 10) }()

	waitFor(t, "sha1 started", func() bool { s, _, _ := rev.counts("o/r", 1, "sha1"); return s == 1 })
	repushAt := time.Now()
	lister.set("o/r", []github.PullRequest{pr(1, "sha2")})
	waitFor(t, "sha1 cancelled", func() bool { _, c, _ := rev.counts("o/r", 1, "sha1"); return c == 1 })

	rev.mu.Lock()
	cancelLatency := rev.cancelAt[headKey("o/r", pr(1, "sha1"))].Sub(repushAt)
	rev.mu.Unlock()

	waitFor(t, "sha2 recorded", func() bool { ok, _ := store.Reviewed(context.Background(), "o/r", 1, "sha2"); return ok })
	totalToNewRecorded := time.Since(repushAt)
	cancel()
	<-done

	t.Logf("repush->cancel latency = %v, repush->sha2 recorded = %v (un-cancelled review duration = 1s)",
		cancelLatency.Round(time.Millisecond), totalToNewRecorded.Round(time.Millisecond))
	if cancelLatency > 500*time.Millisecond {
		t.Errorf("cancel latency = %v, want <= 500ms", cancelLatency)
	}
}
