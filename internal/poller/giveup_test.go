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

func TestFinalAttemptIsSetOnlyOnTheLastAllowedAttempt(t *testing.T) {
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(7, "aaa")}}}
	rev := &fakeReviewer{failPR: map[int]error{7: errors.New("boom")}}
	p := newPoller(lister, newStore(), rev)
	p.MaxAttempts = 3

	for i := 0; i < 3; i++ {
		p.PollOnce(context.Background(), repos("o/r"))
	}
	if len(rev.jobs) != 3 {
		t.Fatalf("attempts = %d, want 3", len(rev.jobs))
	}
	want := []bool{false, false, true}
	for i, w := range want {
		if rev.jobs[i].FinalAttempt != w {
			t.Errorf("attempt %d FinalAttempt = %v, want %v", i+1, rev.jobs[i].FinalAttempt, w)
		}
	}

	// Rate limits do not burn attempts, so FinalAttempt stays false across them.
	revRL := &fakeReviewer{failPR: map[int]error{7: &github.RateLimitError{RetryAfter: time.Second}}}
	pRL := newPoller(lister, newStore(), revRL)
	pRL.MaxAttempts = 2
	for i := 0; i < 3; i++ {
		pRL.PollOnce(context.Background(), repos("o/r"))
	}
	for i, j := range revRL.jobs {
		if j.FinalAttempt {
			t.Errorf("rate-limited attempt %d set FinalAttempt = true, want false", i+1)
		}
	}

	// MaxAttempts=1 marks the very first attempt as final.
	revOne := &fakeReviewer{failPR: map[int]error{7: errors.New("boom")}}
	pOne := newPoller(lister, newStore(), revOne)
	pOne.MaxAttempts = 1
	pOne.PollOnce(context.Background(), repos("o/r"))
	if len(revOne.jobs) != 1 || !revOne.jobs[0].FinalAttempt {
		t.Errorf("MaxAttempts=1 jobs = %+v, want 1 job with FinalAttempt=true", revOne.jobs)
	}
}
