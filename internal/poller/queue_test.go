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

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
)

// errLister is a dynamicLister that can also fail one repository's listing, or
// run onList while the walk is listing a repository.
type errLister struct {
	dynamicLister
	emu  sync.Mutex
	errs map[string]error
	// onList may be called from fetch worker goroutines under concurrent polling,
	// so tests that mutate unsynchronized state should set PollConcurrency = 1
	// or synchronize access inside onList.
	onList func(repo string)
}

func (l *errLister) fail(repo string, err error) {
	l.emu.Lock()
	defer l.emu.Unlock()
	if l.errs == nil {
		l.errs = map[string]error{}
	}
	l.errs[repo] = err
}

func (l *errLister) ListOpenPRs(ctx context.Context, repo string) ([]github.PullRequest, error) {
	if l.onList != nil {
		l.onList(repo)
	}
	l.emu.Lock()
	err := l.errs[repo]
	l.emu.Unlock()
	if err != nil {
		return nil, err
	}
	return l.dynamicLister.ListOpenPRs(ctx, repo)
}

// queueHarness drives daemon cycles one at a time with one review slot and a
// fake clock. PR 1 in o/a holds the slot until release is closed, then fails
// with holderErr if one is given.
type queueHarness struct {
	t       *testing.T
	p       *Poller
	ar      *asyncRun
	lister  *errLister
	gate    *perPRGate
	release chan struct{}
	now     time.Time
}

func newQueueHarness(t *testing.T, holderErr ...error) *queueHarness {
	t.Helper()
	h := &queueHarness{t: t, lister: &errLister{}, gate: newPerPRGate(),
		now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	h.release = h.gate.block(1)
	if len(holderErr) > 0 {
		h.gate.fail(1, holderErr[0])
	}
	h.p = newPoller(h.lister, newStore(), h.gate)
	h.p.MaxConcurrent = 1
	h.p.Now = func() time.Time { return h.now }
	h.ar = newAsyncRun(1)
	h.set("o/a", pr(1, "busy"))
	h.cycle()
	waitFor(t, "slot holder started", func() bool { return h.gate.startsFor(1) == 1 })
	return h
}

func (h *queueHarness) set(repo string, prs ...github.PullRequest) { h.lister.set(repo, prs) }

// cycle runs one daemon cycle one minute after the previous one.
func (h *queueHarness) cycle() Stats {
	h.now = h.now.Add(time.Minute)
	return h.p.pollAsync(context.Background(), repos("o/a", "o/b"), h.ar)
}

func (h *queueHarness) idle() {
	h.t.Helper()
	waitFor(h.t, "slot free", func() bool { return len(h.ar.slots) == 0 })
}

// next frees the slot holder, runs one cycle and requires that PR want, and
// no PR in others, was started.
func (h *queueHarness) next(want int, others ...int) {
	h.t.Helper()
	close(h.release)
	h.idle()
	h.expectStart(want, others...)
}

func (h *queueHarness) expectStart(want int, others ...int) {
	h.t.Helper()
	// Hold want in the slot, or a review that ends at once would free it for
	// the next head within the same cycle.
	hold := h.gate.block(want)
	st := h.cycle()
	if st.Dispatched != 1 {
		h.t.Fatalf("dispatched = %d, want 1", st.Dispatched)
	}
	close(hold)
	h.ar.wg.Wait()
	if h.gate.startsFor(want) != 1 {
		h.t.Fatalf("PR %d starts = %d, want 1", want, h.gate.startsFor(want))
	}
	for _, n := range others {
		if h.gate.startsFor(n) != 0 {
			h.t.Fatalf("PR %d started ahead of PR %d", n, want)
		}
	}
}

func TestOldestWaitingHeadGetsTheNextFreeSlotAcrossRepos(t *testing.T) {
	h := newQueueHarness(t)
	h.set("o/b", pr(2, "old"))
	h.cycle()
	h.set("o/a", pr(1, "busy"), pr(3, "young"))
	h.cycle()
	h.next(2, 3)
	h.expectStart(3)
}

func TestNewHeadStartsOverInTheQueue(t *testing.T) {
	h := newQueueHarness(t)
	h.set("o/b", pr(2, "v1"))
	h.cycle()
	h.set("o/a", pr(1, "busy"), pr(3, "c"))
	h.cycle()
	h.set("o/b", pr(2, "v2"))
	h.cycle()
	h.next(3, 2)
}

func TestDraftHeadIsForgotten(t *testing.T) {
	h := newQueueHarness(t)
	h.set("o/b", pr(2, "b"))
	h.cycle()
	h.set("o/a", pr(1, "busy"), pr(3, "c"))
	h.cycle()
	draft := pr(2, "b")
	draft.Draft = true
	h.set("o/b", draft)
	h.cycle()
	h.set("o/b", pr(2, "b"))
	h.cycle()
	h.next(3, 2)
}

func TestClosedHeadIsForgottenEvenWhenAnotherRepoFailsToList(t *testing.T) {
	h := newQueueHarness(t)
	h.set("o/b", pr(2, "b"))
	h.cycle()
	h.set("o/a", pr(1, "busy"), pr(3, "c"))
	h.cycle()
	h.lister.fail("o/a", errors.New("boom"))
	h.set("o/b")
	h.cycle()
	h.lister.fail("o/a", nil)
	h.set("o/b", pr(2, "b"))
	h.cycle()
	h.next(3, 2)
}

func TestFailedListingKeepsAgesAndDoesNotHoldTheSlot(t *testing.T) {
	h := newQueueHarness(t)
	h.set("o/b", pr(2, "b"))
	h.cycle()
	h.set("o/a", pr(1, "busy"), pr(3, "c"), pr(4, "d"))
	h.cycle()
	h.lister.fail("o/b", errors.New("boom"))
	release3 := h.gate.block(3)
	close(h.release)
	h.idle()
	h.cycle() // o/b is unlisted: the slot goes to the oldest listed head
	waitFor(t, "PR 3 started", func() bool { return h.gate.startsFor(3) == 1 })
	h.lister.fail("o/b", nil)
	h.release = release3
	h.next(2, 4)
}

func TestHeadWaitingOnChecksKeepsItsAge(t *testing.T) {
	h := newQueueHarness(t)
	checks := &queueChecks{}
	h.p.Checks, h.p.WaitForChecks = checks, true
	h.set("o/b", pr(2, "b"))
	h.cycle()
	h.set("o/a", pr(1, "busy"), pr(3, "c"))
	h.cycle()
	checks.pending = "b"
	h.cycle()
	checks.pending = ""
	h.next(2, 3)
}

// queueChecks reports one running check on the head named by pending.
type queueChecks struct{ pending string }

func (c *queueChecks) ListCheckRuns(_ context.Context, _, sha string) ([]github.CheckRun, error) {
	if sha == c.pending {
		return []github.CheckRun{{Name: "ci", Status: "in_progress"}}, nil
	}
	return nil, nil
}

func TestDuplicateListingQueuesOneHead(t *testing.T) {
	h := newQueueHarness(t)
	h.set("o/b", pr(2, "b"), pr(2, "b"))
	if st := h.cycle(); st.Queued != 1 {
		t.Fatalf("queued = %d, want 1", st.Queued)
	}
	h.next(2)
}

func TestFailedReviewGoesToTheBackOfTheQueue(t *testing.T) {
	h := newQueueHarness(t, errors.New("engine broke"))
	h.set("o/b", pr(2, "b"))
	h.cycle()
	h.next(2)
}

func TestRateLimitedReviewKeepsItsAge(t *testing.T) {
	h := newQueueHarness(t, &engine.TransientError{RetryAfter: time.Millisecond})
	h.set("o/b", pr(2, "b"))
	h.cycle()
	close(h.release)
	h.idle()
	h.ar.consumeBackoff(h.now.Add(time.Hour))
	h.cycle()
	h.ar.wg.Wait()
	if h.gate.startsFor(1) != 2 || h.gate.startsFor(2) != 0 {
		t.Fatalf("starts: PR1=%d PR2=%d, want the rate limited head retried first", h.gate.startsFor(1), h.gate.startsFor(2))
	}
}

func TestRecurringRateLimitLateInTheWalkStillStartsTheOldestHeadFoundBeforeIt(t *testing.T) {
	h := newQueueHarness(t)
	h.set("o/a", pr(1, "busy"), pr(3, "c"))
	h.cycle()
	h.set("o/a", pr(1, "busy"), pr(4, "d"), pr(3, "c"))
	h.cycle()
	close(h.release)
	h.idle()
	h.lister.fail("o/b", &github.RateLimitError{RetryAfter: time.Second})
	for _, want := range []int{3, 4} {
		hold := h.gate.block(want)
		st := h.cycle()
		if st.Dispatched != 1 || st.Backoff != time.Second {
			t.Fatalf("stats = %+v, want one dispatch and a 1s backoff", st)
		}
		close(hold)
		h.ar.wg.Wait()
		if h.gate.startsFor(want) != 1 {
			t.Fatalf("PR %d starts = %d, want 1", want, h.gate.startsFor(want))
		}
	}
}

func TestRunningReviewRateLimitOrShutdownDuringTheWalkStartsNothing(t *testing.T) {
	for name, interrupt := range map[string]func(*queueHarness, context.CancelFunc){
		"worker rate limit": func(h *queueHarness, _ context.CancelFunc) { h.ar.noteBackoff(time.Second, h.now) },
		"shutdown":          func(_ *queueHarness, cancel context.CancelFunc) { cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			h := newQueueHarness(t)
			h.set("o/a", pr(1, "busy"), pr(3, "c"))
			h.cycle()
			close(h.release)
			h.idle()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h.lister.onList = func(repo string) {
				if repo == "o/b" {
					interrupt(h, cancel)
				}
			}
			if st := h.p.pollAsync(ctx, repos("o/a", "o/b"), h.ar); st.Dispatched != 0 {
				t.Fatalf("stats = %+v, want no dispatch", st)
			}
		})
	}
}

// freeingStatuses frees the review slot while the first "queued" status is
// being published, as a worker finishing at that moment would.
type freeingStatuses struct{ free func() }

func (f *freeingStatuses) CreateCommitStatus(_ context.Context, _, _ string, s github.CommitStatus) error {
	if s.Description == "queued for review" && f.free != nil {
		free := f.free
		f.free = nil
		free()
	}
	return nil
}

func TestSlotFreedWhileQueueingDoesNotGoToAYoungerHead(t *testing.T) {
	h := newQueueHarness(t)
	statuses := &freeingStatuses{}
	h.p.Statuses = statuses
	h.set("o/b", pr(2, "b"))
	h.cycle()
	h.set("o/a", pr(1, "busy"), pr(3, "c"))
	h.cycle()
	delete(h.p.lastStatus, headKey("o/b", pr(2, "b")))
	statuses.free = func() { close(h.release); h.idle() }
	if st := h.cycle(); st.Dispatched != 0 || st.Queued != 2 {
		t.Fatalf("stats = %+v, want both heads left queued", st)
	}
	h.expectStart(2, 3)
}

func TestDispatchLogsHowLongTheHeadWaited(t *testing.T) {
	h := newQueueHarness(t)
	var buf bytes.Buffer
	var mu sync.Mutex
	h.p.Log = slog.New(slog.NewTextHandler(lockedWriter{&mu, &buf}, nil))
	h.set("o/b", pr(2, "b"))
	h.cycle()
	h.cycle()
	h.next(2)
	mu.Lock()
	defer mu.Unlock()
	// Two cycles one minute apart after the head was first found ready.
	if !strings.Contains(buf.String(), `msg="review slot acquired" repo=o/b pr=2 sha=b waited=2m0s`) {
		t.Fatalf("log lacks the waited duration:\n%s", buf.String())
	}
}

type lockedWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}
