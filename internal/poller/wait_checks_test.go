package poller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
)

type fakeChecks struct {
	runs map[string][]github.CheckRun
	err  error
}

func (f *fakeChecks) ListCheckRuns(_ context.Context, _ string, sha string) ([]github.CheckRun, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.runs[sha], nil
}

func TestWaitForChecksDefersUntilCompleted(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(11, "sha1")}}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha1": {
			{Name: "go-core", Status: "completed", Conclusion: "success"},
			{Name: "live-backend", Status: "in_progress"},
		},
	}}
	rev := &fakeReviewer{result: Result{ReviewID: "r1"}}
	p := newPoller(lister, store, rev)
	p.Checks = checks
	p.WaitForChecks = true
	p.WaitForChecksTimeout = 30 * time.Minute

	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.WaitingForChecks != 1 || st.Reviewed != 0 || st.Failed != 0 {
		t.Fatalf("cycle 1 stats = %+v, want WaitingForChecks=1 Reviewed=0 Failed=0", st)
	}
	if len(rev.jobs) != 0 || len(store.records) != 0 {
		t.Fatalf("unexpected dispatch while checks pending: jobs=%d records=%d", len(rev.jobs), len(store.records))
	}

	checks.runs["sha1"][1] = github.CheckRun{Name: "live-backend", Status: "completed", Conclusion: "failure"}
	st2 := p.PollOnce(context.Background(), repos("o/r"))
	if st2.WaitingForChecks != 0 || st2.Reviewed != 1 {
		t.Fatalf("cycle 2 stats = %+v, want WaitingForChecks=0 Reviewed=1", st2)
	}
	if len(rev.jobs) != 1 || len(store.records) != 1 {
		t.Fatalf("expected 1 review after checks completed: jobs=%d records=%d", len(rev.jobs), len(store.records))
	}
}

func TestWaitForChecksReviewsImmediatelyWhenNoChecksExist(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(12, "sha2")}}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{"sha2": nil}}
	rev := &fakeReviewer{result: Result{ReviewID: "r2"}}
	p := newPoller(lister, store, rev)
	p.Checks = checks
	p.WaitForChecks = true

	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.WaitingForChecks != 0 || st.Reviewed != 1 {
		t.Fatalf("stats = %+v, want immediate review when repo has 0 check runs", st)
	}
}

func TestWaitForChecksProceedsAfterTimeout(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(13, "sha3")}}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha3": {{Name: "stuck-lane", Status: "queued"}},
	}}
	rev := &fakeReviewer{result: Result{ReviewID: "r3"}}
	now := time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC)
	p := newPoller(lister, store, rev)
	p.Checks = checks
	p.WaitForChecks = true
	p.WaitForChecksTimeout = 20 * time.Minute
	p.Now = func() time.Time { return now }

	if st := p.PollOnce(context.Background(), repos("o/r")); st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("at t=0 stats = %+v, want waiting", st)
	}
	now = now.Add(19 * time.Minute)
	if st := p.PollOnce(context.Background(), repos("o/r")); st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("at t=19m stats = %+v, want still waiting", st)
	}
	now = now.Add(2 * time.Minute)
	if st := p.PollOnce(context.Background(), repos("o/r")); st.WaitingForChecks != 0 || st.Reviewed != 1 {
		t.Fatalf("at t=21m stats = %+v, want timeout fallback to review", st)
	}
}

func TestWaitForChecksErrorDefersWithoutBurningAttempts(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(14, "sha4")}}}
	checks := &fakeChecks{err: errors.New("transient 502")}
	rev := &fakeReviewer{result: Result{ReviewID: "r4"}}
	p := newPoller(lister, store, rev)
	p.Checks = checks
	p.WaitForChecks = true
	p.MaxAttempts = 1

	for i := 0; i < 3; i++ {
		st := p.PollOnce(context.Background(), repos("o/r"))
		if st.WaitingForChecks != 1 || st.GivenUp != 0 || st.Failed != 0 {
			t.Fatalf("cycle %d stats = %+v, want WaitingForChecks=1 GivenUp=0 Failed=0", i, st)
		}
	}
	checks.err = nil
	if st := p.PollOnce(context.Background(), repos("o/r")); st.Reviewed != 1 {
		t.Fatalf("after recovery stats = %+v, want Reviewed=1", st)
	}
}

func TestWaitForChecksDisabledDispatchesImmediately(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(15, "sha5")}}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha5": {{Name: "live-backend", Status: "in_progress"}},
	}}
	rev := &fakeReviewer{result: Result{ReviewID: "r5"}}
	p := newPoller(lister, store, rev)
	p.Checks = checks
	p.WaitForChecks = false

	if st := p.PollOnce(context.Background(), repos("o/r")); st.Reviewed != 1 || st.WaitingForChecks != 0 {
		t.Fatalf("stats = %+v, want Reviewed=1 when WaitForChecks=false", st)
	}
}
