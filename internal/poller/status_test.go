package poller

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
)

type statusCall struct {
	repo   string
	sha    string
	status github.CommitStatus
}

type fakeStatuses struct {
	mu    sync.Mutex
	calls []statusCall
	err   error
}

func (f *fakeStatuses) CreateCommitStatus(_ context.Context, repo, sha string, status github.CommitStatus) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, statusCall{repo: repo, sha: sha, status: status})
	return f.err
}

func TestWaitForChecksIgnoresConfiguredTailJobs(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(21, "sha-ig")}}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-ig": {
			{Name: "go-core-complete", Status: "completed", Conclusion: "success"},
			{Name: "call-docker-publish / verify-reproducibility", Status: "in_progress"},
			{Name: "Cloudflare Pages", Status: "queued"},
		},
	}}
	rev := &fakeReviewer{result: Result{ReviewID: "901"}}
	p := newPoller(lister, store, rev)
	p.Checks = checks
	p.WaitForChecks = true
	p.WaitForChecksIgnore = []string{"verify-reproducibility", "cloudflare pages"}

	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.WaitingForChecks != 0 || st.Reviewed != 1 {
		t.Fatalf("stats = %+v, want immediate review when only ignored checks are pending", st)
	}
}

func TestCommitStatusLifecycleCleanAndBlocking(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(22, "sha-life")}}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-life": {{Name: "go-race", Status: "in_progress"}},
	}}
	statuses := &fakeStatuses{}
	rev := &fakeReviewer{result: Result{ReviewID: "555", P1: 1, MissingProof: 1, Blocking: true}}
	p := newPoller(lister, store, rev)
	p.Checks = checks
	p.WaitForChecks = true
	p.Statuses = statuses
	p.StatusContext = "reviewd"

	// Cycle 1 & 2: waiting for CI -> single deduplicated pending status.
	p.PollOnce(context.Background(), repos("o/r"))
	p.PollOnce(context.Background(), repos("o/r"))
	if len(statuses.calls) != 1 || statuses.calls[0].status.State != "pending" || !strings.Contains(statuses.calls[0].status.Description, "waiting") {
		t.Fatalf("after 2 wait cycles, calls = %+v, want 1 pending waiting status", statuses.calls)
	}

	// Cycle 3: CI finishes -> reviewing pending -> failure with target URL.
	checks.runs["sha-life"][0] = github.CheckRun{Name: "go-race", Status: "completed", Conclusion: "success"}
	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.Reviewed != 1 {
		t.Fatalf("cycle 3 stats = %+v, want Reviewed=1", st)
	}
	if len(statuses.calls) != 3 {
		t.Fatalf("status calls = %+v, want 3 (waiting, reviewing, failure)", statuses.calls)
	}
	if statuses.calls[1].status.State != "pending" || !strings.Contains(statuses.calls[1].status.Description, "reviewing") {
		t.Errorf("call[1] = %+v, want pending reviewing", statuses.calls[1])
	}
	got := statuses.calls[2].status
	if got.State != "failure" || got.Context != "reviewd" || !strings.Contains(got.TargetURL, "/o/r/pull/22#pullrequestreview-555") {
		t.Errorf("call[2] = %+v, want failure with review target URL", got)
	}
}

func TestCommitStatusCleanAndErrorOnGiveUpAndBestEffort(t *testing.T) {
	t.Run("clean publishes success even when status API error is non-fatal", func(t *testing.T) {
		store := newStore()
		lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(23, "sha-clean")}}}
		statuses := &fakeStatuses{err: errors.New("403 missing statuses:write")}
		rev := &fakeReviewer{result: Result{ReviewID: "777", P2: 1, Blocking: false}}
		p := newPoller(lister, store, rev)
		p.Statuses = statuses
		p.StatusContext = "reviewd"

		st := p.PollOnce(context.Background(), repos("o/r"))
		if st.Reviewed != 1 || st.Failed != 0 || len(store.records) != 1 {
			t.Fatalf("status API error must not fail review: stats=%+v records=%d", st, len(store.records))
		}
		if len(statuses.calls) != 2 || statuses.calls[1].status.State != "success" {
			t.Fatalf("calls = %+v, want reviewing + success", statuses.calls)
		}
	})

	t.Run("give up publishes error status", func(t *testing.T) {
		store := newStore()
		lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(24, "sha-err")}}}
		statuses := &fakeStatuses{}
		rev := &fakeReviewer{failPR: map[int]error{24: errors.New("engine parse failure")}}
		p := newPoller(lister, store, rev)
		p.Statuses = statuses
		p.StatusContext = "reviewd"
		p.MaxAttempts = 2
		p.Now = func() time.Time { return time.Now() }

		p.PollOnce(context.Background(), repos("o/r"))
		p.PollOnce(context.Background(), repos("o/r"))
		last := statuses.calls[len(statuses.calls)-1].status
		if last.State != "error" || !strings.Contains(last.Description, "gave up") {
			t.Fatalf("last status after MaxAttempts = %+v, want error gave up", last)
		}
	})
}

func TestStatusSuccessSaysWhenProofWasNotShown(t *testing.T) {
	for _, tc := range []struct {
		missing int
		want    string
	}{
		{1, "1 proof item not shown"},
		{2, "2 proof items not shown"},
	} {
		store := newStore()
		lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(31, "sha-proof")}}}
		statuses := &fakeStatuses{}
		rev := &fakeReviewer{result: Result{ReviewID: "901", P2: 1, MissingProof: tc.missing, Blocking: false}}
		p := newPoller(lister, store, rev)
		p.Statuses = statuses
		p.StatusContext = "reviewd"

		p.PollOnce(context.Background(), repos("o/r"))
		last := statuses.calls[len(statuses.calls)-1].status
		if last.State != "success" {
			t.Fatalf("missing=%d: state = %q, want success: missing proof is not a code defect", tc.missing, last.State)
		}
		if !strings.Contains(last.Description, tc.want) {
			t.Errorf("missing=%d: description = %q, want it to contain %q", tc.missing, last.Description, tc.want)
		}
	}
}
