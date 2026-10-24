package poller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
)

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

func TestAHeadListedTwiceInOneCycleIsReviewedOnce(t *testing.T) {
	// GitHub's offset pagination can show one pull request on two pages when
	// another is opened while the listing is read.
	for _, max := range []int{1, 3} {
		lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa"), pr(8, "bbb"), pr(7, "aaa")}}}
		rev := &fakeReviewer{}
		p := newPoller(lister, newStore(), rev)
		p.MaxConcurrent = max

		st := p.PollOnce(context.Background(), repos("o/r"))
		if len(rev.jobs) != 2 || st.Reviewed != 2 {
			t.Errorf("max=%d: reviews started = %d, stats = %+v; want 2 (the repeat of #7 must not be posted twice)", max, len(rev.jobs), st)
		}
		if st.PRsSeen != 2 {
			t.Errorf("max=%d: PRsSeen = %d, want the repeat not counted", max, st.PRsSeen)
		}
	}
}
