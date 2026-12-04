package poller

import (
	"context"
	"testing"
	"time"
)

// inFlightHarness has PR 1's head "busy" under a review that will end on a
// rate limit, and PR 2 queued behind it.
func inFlightHarness(t *testing.T) *queueHarness {
	t.Helper()
	h := newQueueHarness(t, errTransient)
	h.set("o/b", pr(2, "b"))
	h.cycle()
	return h
}

// endReview releases PR 1's review and serves its backoff.
func (h *queueHarness) endReview() {
	h.t.Helper()
	close(h.release)
	h.idle()
	h.ar.consumeBackoff(h.now.Add(time.Hour))
}

func (h *queueHarness) expectPR2Next() {
	h.t.Helper()
	h.expectStart(2)
	if got := h.gate.startsFor(1); got != 1 {
		h.t.Fatalf("PR 1 starts = %d, want 1: its old place was restored", got)
	}
}

func TestRateLimitedReviewOfAPushedAwayHeadDoesNotRestoreItsPlace(t *testing.T) {
	h := inFlightHarness(t)
	h.set("o/a", pr(1, "v2"))
	h.cycle()
	h.endReview()
	h.set("o/a", pr(1, "busy")) // pushed back before the next poll
	h.expectPR2Next()
}

func TestRateLimitedReviewOfARemovedRepoDoesNotRestoreItsPlace(t *testing.T) {
	h := inFlightHarness(t)
	h.p.pollAsync(context.Background(), repos("o/b"), h.ar)
	h.endReview()
	h.expectPR2Next()
}

func TestHeadListedAgainBeforeItsReviewEndsKeepsItsPlace(t *testing.T) {
	h := inFlightHarness(t)
	h.set("o/a", pr(1, "v2"))
	h.cycle()
	h.set("o/a", pr(1, "busy"))
	h.cycle()
	h.endReview()
	h.cycle()
	h.ar.wg.Wait()
	if h.gate.startsFor(1) != 2 || h.gate.startsFor(2) != 0 {
		t.Fatalf("starts: PR1=%d PR2=%d, want PR 1 retried first", h.gate.startsFor(1), h.gate.startsFor(2))
	}
}

func TestTransientCountSurvivesAListingThatOmitsAnInFlightHead(t *testing.T) {
	h := newQueueHarness(t, errTransient)
	close(h.release)
	for range maxTransientKeeps - 1 {
		h.settle()
	}
	h.idle()
	h.ar.consumeBackoff(h.now.Add(time.Hour))
	hold := h.gate.block(1)
	h.cycle() // starts the review whose failure is one past the bound
	h.set("o/a")
	h.cycle()
	h.set("o/a", pr(1, "busy"))
	h.cycle()
	close(hold)
	h.idle()
	h.p.mu.Lock()
	defer h.p.mu.Unlock()
	st := h.p.readySince[headKey("o/a", pr(1, "busy"))]
	if st.transient != maxTransientKeeps+1 || !st.since.IsZero() {
		t.Fatalf("state = %+v, want %d failures in a row and no kept place", st, maxTransientKeeps+1)
	}
}
