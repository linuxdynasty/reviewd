package poller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
)

var errTransient = &engine.TransientError{RetryAfter: time.Millisecond}

// settle waits for running reviews, serves their backoff as Run would, and
// runs the next cycle to completion.
func (h *queueHarness) settle() {
	h.t.Helper()
	h.idle()
	h.ar.consumeBackoff(h.now.Add(time.Hour))
	h.cycle()
	h.ar.wg.Wait()
}

func TestHeadThatAlwaysFailsTransientDoesNotStarveOthers(t *testing.T) {
	h := newQueueHarness(t, errTransient)
	h.set("o/b", pr(2, "b"))
	h.cycle()
	close(h.release)
	for range maxTransientKeeps {
		h.settle()
	}
	if got, other := h.gate.startsFor(1), h.gate.startsFor(2); got != 1+maxTransientKeeps || other != 0 {
		t.Fatalf("starts: PR1=%d PR2=%d, want PR1 to keep its place %d times", got, other, maxTransientKeeps)
	}
	h.idle()
	h.ar.consumeBackoff(h.now.Add(time.Hour))
	h.expectStart(2)
	if got := h.gate.startsFor(1); got != 1+maxTransientKeeps {
		t.Fatalf("PR 1 starts = %d, want %d", got, 1+maxTransientKeeps)
	}
}

func TestTransientFailureCountIsConsecutive(t *testing.T) {
	h := newQueueHarness(t, errTransient)
	close(h.release)
	key := headKey("o/a", pr(1, "busy"))
	kept := func() bool {
		h.idle()
		h.p.mu.Lock()
		defer h.p.mu.Unlock()
		return !h.p.readySince[key].since.IsZero()
	}
	for i := range maxTransientKeeps {
		if !kept() {
			t.Fatalf("transient failure %d lost the age", i+1)
		}
		h.settle()
	}
	if kept() {
		t.Fatal("age kept past the bound")
	}
	h.gate.fail(1, errors.New("engine broke"))
	h.settle()
	h.gate.fail(1, errTransient)
	h.settle()
	if !kept() {
		t.Fatal("an ordinary failure did not reset the transient count")
	}
}

// flakyStatuses fails the first failures publishes of "queued for review".
type flakyStatuses struct {
	fakeStatuses
	failures int
}

func (f *flakyStatuses) CreateCommitStatus(ctx context.Context, repo, sha string, s github.CommitStatus) error {
	_ = f.fakeStatuses.CreateCommitStatus(ctx, repo, sha, s)
	if s.Description == "queued for review" && f.failures > 0 {
		f.failures--
		return &github.RateLimitError{RetryAfter: time.Second}
	}
	return nil
}

func TestFailedStatusPublishIsRetriedUntilItSucceeds(t *testing.T) {
	h := newQueueHarness(t)
	statuses := &flakyStatuses{failures: 1}
	h.p.Statuses = statuses
	h.set("o/b", pr(2, "b"))
	for range 3 {
		h.cycle()
	}
	if got := statuses.countFor("b", "pending", "queued for review"); got != 2 {
		t.Fatalf("queued publishes = %d, want a retry after the failure and none after the success", got)
	}
	close(h.release)
	h.ar.wg.Wait()
}

func TestRateLimitReportedAsTheSlotIsTakenReleasesIt(t *testing.T) {
	h := newQueueHarness(t)
	h.set("o/a", pr(1, "busy"), pr(3, "c"))
	h.cycle()
	close(h.release)
	h.idle()
	// o/b lists no heads, so the first clock read after it is startReady's,
	// between its check for a halt and taking the slot. Keep listing serial
	// here so onList("o/b") runs strictly after o/a is dispatched.
	h.p.PollConcurrency = 1
	armed := false
	h.lister.onList = func(repo string) { armed = repo == "o/b" }
	h.p.Now = func() time.Time {
		if armed {
			armed = false
			h.ar.noteBackoff(time.Second, h.now)
		}
		return h.now
	}
	st := h.cycle()
	if st.Dispatched != 0 || st.Backoff != time.Second {
		t.Fatalf("stats = %+v, want the late rate limit to stop the dispatch", st)
	}
	if n := len(h.ar.slots); n != 0 {
		t.Fatalf("slots held = %d, want 0", n)
	}
}

func TestRepoRemovedFromTargetsLosesItsAges(t *testing.T) {
	h := newQueueHarness(t)
	h.set("o/b", pr(2, "b"))
	h.cycle()
	h.set("o/a", pr(1, "busy"), pr(3, "c"))
	h.cycle()
	h.p.pollAsync(context.Background(), repos("o/a"), h.ar)
	h.next(3, 2)
}
