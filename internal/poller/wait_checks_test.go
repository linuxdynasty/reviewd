package poller

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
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

func TestWaitForChecksIgnoreMatching(t *testing.T) {
	cases := []struct {
		name      string
		patterns  []string
		checkName string
		want      bool
	}{
		{
			name:      "exact match case-insensitive",
			patterns:  []string{"cloudflare pages"},
			checkName: "Cloudflare Pages",
			want:      true,
		},
		{
			name:      "workflow slash job suffix match",
			patterns:  []string{"scheduled-freshness-scale"},
			checkName: "call-postgres-scheduled-live / scheduled-freshness-scale",
			want:      true,
		},
		{
			name:      "workflow slash job suffix match case-insensitive",
			patterns:  []string{"Scheduled-Freshness-Scale"},
			checkName: "call-postgres-scheduled-live / scheduled-freshness-scale",
			want:      true,
		},
		{
			name:      "nested workflow suffix match",
			patterns:  []string{"leaf-job"},
			checkName: "outer / middle / leaf-job",
			want:      true,
		},
		{
			name:      "explicit workflow glob match",
			patterns:  []string{"call-postgres-scheduled-live / *"},
			checkName: "call-postgres-scheduled-live / scheduled-freshness-scale",
			want:      true,
		},
		{
			name:      "explicit job suffix glob match",
			patterns:  []string{"scheduled-*"},
			checkName: "call-postgres-scheduled-live / scheduled-freshness-scale",
			want:      true,
		},
		{
			name:      "unrelated partial substring must not match",
			patterns:  []string{"freshness"},
			checkName: "call-postgres-scheduled-live / scheduled-freshness-scale",
			want:      false,
		},
		{
			name:      "partial prefix substring must not match",
			patterns:  []string{"scheduled"},
			checkName: "call-postgres-scheduled-live / scheduled-freshness-scale",
			want:      false,
		},
		{
			name:      "workflow prefix alone without glob must not match",
			patterns:  []string{"call-postgres-scheduled-live"},
			checkName: "call-postgres-scheduled-live / scheduled-freshness-scale",
			want:      false,
		},
		{
			name:      "substring inside bare job name must not match",
			patterns:  []string{"core"},
			checkName: "go-core-complete",
			want:      false,
		},
		{
			name:      "invalid glob pattern safely does not match",
			patterns:  []string{"[unclosed"},
			checkName: "go-core-complete",
			want:      false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &Poller{WaitForChecksIgnore: tc.patterns}
			got := p.isIgnoredCheck(tc.checkName)
			if got != tc.want {
				t.Errorf("isIgnoredCheck(%q) with patterns %v = %v, want %v", tc.checkName, tc.patterns, got, tc.want)
			}
		})
	}
}

func TestWaitForChecksLogsPendingNamesCappedAtFive(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {pr(16, "sha6")}}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha6": {
			{Name: "done-check", Status: "completed", Conclusion: "success"},
			{Name: "call-postgres-scheduled-live / scheduled-freshness-scale", Status: "in_progress"},
			{Name: "check-1", Status: "in_progress"},
			{Name: "check-2", Status: "queued"},
			{Name: "check-3", Status: "in_progress"},
			{Name: "check-4", Status: "queued"},
			{Name: "check-5", Status: "in_progress"},
			{Name: "check-6", Status: "in_progress"},
		},
	}}
	var buf bytes.Buffer
	p := newPoller(lister, store, &fakeReviewer{})
	p.Log = slog.New(slog.NewTextHandler(&buf, nil))
	p.Checks = checks
	p.WaitForChecks = true
	p.WaitForChecksIgnore = []string{"scheduled-freshness-scale"}

	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.WaitingForChecks != 1 {
		t.Fatalf("stats = %+v, want WaitingForChecks=1", st)
	}
	logged := buf.String()
	wantNames := "check-1, check-2, check-3, check-4, check-5"
	if !strings.Contains(logged, wantNames) {
		t.Errorf("log output = %q, want pending_names containing %q", logged, wantNames)
	}
	if strings.Contains(logged, "check-6") {
		t.Errorf("log output = %q, must cap pending_names at 5", logged)
	}
	if strings.Contains(logged, "scheduled-freshness-scale") || strings.Contains(logged, "done-check") {
		t.Errorf("log output = %q, must exclude ignored and completed checks from pending_names", logged)
	}
}
