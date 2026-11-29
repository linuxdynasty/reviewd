package poller

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

type fakeWorkflows struct {
	mu      sync.Mutex
	waiting map[string]bool
	err     error
	calls   int
}

func (f *fakeWorkflows) HasActionRequiredWorkflows(_ context.Context, _, sha string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return false, f.err
	}
	return f.waiting[sha], nil
}

type fakeComments struct {
	mu    sync.Mutex
	byPR  map[int][]github.IssueComment
	err   error
	calls int
}

func (f *fakeComments) ListIssueComments(_ context.Context, _ string, number int) ([]github.IssueComment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	out := make([]github.IssueComment, len(f.byPR[number]))
	copy(out, f.byPR[number])
	return out, nil
}

func gatedRepo(mode string, allow []string) []targets.Resolved {
	return []targets.Resolved{{
		FullName:          "o/r",
		Engine:            "muse",
		AutoReviewGated:   true,
		AutoReviewAuthors: allow,
		ExternalPRTrigger: mode,
		TriggerAuthors:    []string{"@owner", "@member", "@collaborator"},
	}}
}

func TestParseTriggerCommandAndAuthorMatches(t *testing.T) {
	cases := []struct {
		body    string
		wantOK  bool
		wantSHA string
	}{
		{"/reviewd", true, ""},
		{"  /REVIEWD  ", true, ""},
		{"Looks good, running:\n/reviewd a1b2c3d\nthanks", true, "a1b2c3d"},
		{"/reviewd A1B2C3D4E5F60708", true, "a1b2c3d4e5f60708"},
		{"> /reviewd", false, ""},
		{"```\n/reviewd\n```", false, ""},
		{"```text\n/reviewd a1b2c3d\n```", false, ""},
		{"~~~\n/reviewd\n~~~", false, ""},
		{"```\nexample\n```\n/reviewd a1b2c3d", true, "a1b2c3d"},
		{"please run /reviewd later", false, ""},
		{"/reviewd abc", false, ""},
		{"/reviewd zzzzzzz", false, ""},
		{"/reviewd a1b2c3d extra", false, ""},
	}
	for _, tc := range cases {
		ok, sha := parseTriggerCommand(tc.body)
		if ok != tc.wantOK || sha != tc.wantSHA {
			t.Errorf("parseTriggerCommand(%q) = (%v, %q), want (%v, %q)", tc.body, ok, sha, tc.wantOK, tc.wantSHA)
		}
	}
	if !authorMatches("Alice", "NONE", []string{"alice"}) {
		t.Error("expected case-insensitive login match")
	}
	if !authorMatches("ext", "COLLABORATOR", []string{"@collaborator"}) {
		t.Error("expected @collaborator association match")
	}
	if authorMatches("ext", "FIRST_TIME_CONTRIBUTOR", []string{"@owner", "@collaborator", "friend"}) {
		t.Error("unexpected match for untrusted external contributor")
	}
}

func TestActionRequiredWorkflowHoldsIndefinitelyUntilApproved(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	wf := &fakeWorkflows{waiting: map[string]bool{"sha1111": true}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{"sha1111": nil}}
	statuses := &fakeStatuses{}
	rev := &fakeReviewer{}
	p := &Poller{
		Lister:               &fakeLister{prs: map[string][]github.PullRequest{"o/r": {{Number: 1, HeadSHA: "sha1111", Author: "ext"}}}},
		Checks:               checks,
		Workflows:            wf,
		Statuses:             statuses,
		Store:                newStore(),
		Reviewer:             rev,
		WaitForChecks:        true,
		WaitForChecksTimeout: 10 * time.Minute,
		Now:                  func() time.Time { return now },
	}
	// Cycle 1: held with "waiting for workflow approval".
	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("cycle 1 stats = %+v, want WaitingForChecks=1 Reviewed=0", st)
	}
	// Cycle 2: 2 hours later (well past WaitForChecksTimeout) — STILL held.
	now = now.Add(2 * time.Hour)
	st = p.PollOnce(context.Background(), repos("o/r"))
	if st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("cycle 2 after timeout stats = %+v, want still held (WaitingForChecks=1 Reviewed=0)", st)
	}
	if len(statuses.calls) != 1 || statuses.calls[0].status.Description != "waiting for workflow approval" {
		t.Fatalf("statuses = %+v, want 1 deduplicated workflow-approval status", statuses.calls)
	}
	// Maintainer clicks "Approve and run": action_required clears and CI completes.
	wf.waiting["sha1111"] = false
	checks.runs["sha1111"] = []github.CheckRun{{Name: "test", Status: "completed", Conclusion: "success"}}
	st = p.PollOnce(context.Background(), repos("o/r"))
	if st.Reviewed != 1 || st.WaitingForChecks != 0 {
		t.Fatalf("cycle 3 after approval stats = %+v, want Reviewed=1 WaitingForChecks=0", st)
	}
}

func TestActionRequiredWorkflow403DegradesGracefullyOnce(t *testing.T) {
	wf := &fakeWorkflows{err: &github.APIError{Status: 403, Path: "/repos/o/r/actions/runs", Message: "forbidden"}}
	rev := &fakeReviewer{}
	p := &Poller{
		Lister:        &fakeLister{prs: map[string][]github.PullRequest{"o/r": {{Number: 1, HeadSHA: "aaa1111"}}}},
		Checks:        &fakeChecks{runs: map[string][]github.CheckRun{}},
		Workflows:     wf,
		Store:         newStore(),
		Reviewer:      rev,
		WaitForChecks: true,
	}
	st := p.PollOnce(context.Background(), repos("o/r"))
	if st.Reviewed != 1 || st.WaitingForChecks != 0 {
		t.Fatalf("403 degraded stats = %+v, want Reviewed=1 WaitingForChecks=0", st)
	}
}

func TestExternalGateCommentModeAndReplayProtection(t *testing.T) {
	led, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()

	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {
			{Number: 1, HeadSHA: "aaa11112222", Author: "friend-dev", AuthorAssociation: "CONTRIBUTOR"},
			{Number: 2, HeadSHA: "bbb22223333", Author: "stranger", AuthorAssociation: "FIRST_TIME_CONTRIBUTOR"},
		},
	}}
	comments := &fakeComments{byPR: map[int][]github.IssueComment{
		2: {
			// Stranger trying to trigger reviewd themselves must be ignored.
			{ID: 10, Author: "stranger", AuthorAssociation: "FIRST_TIME_CONTRIBUTOR", Body: "/reviewd"},
			// Maintainer quoting /reviewd or targeting wrong SHA must be ignored.
			{ID: 11, Author: "owner-user", AuthorAssociation: "OWNER", Body: "> /reviewd"},
			{ID: 12, Author: "owner-user", AuthorAssociation: "OWNER", Body: "/reviewd deadbee"},
		},
	}}
	statuses := &fakeStatuses{}
	rev := &fakeReviewer{}
	p := &Poller{
		Lister:   lister,
		Comments: comments,
		Triggers: led,
		Statuses: statuses,
		Store:    led,
		Reviewer: rev,
	}
	rlist := gatedRepo(config.ExternalPRTriggerComment, []string{"@owner", "@collaborator", "friend-dev"})

	// Cycle 1: allowlisted friend PR #1 auto-reviews; external PR #2 holds at AwaitingApproval.
	st := p.PollOnce(context.Background(), rlist)
	if st.Reviewed != 1 || st.AwaitingApproval != 1 {
		t.Fatalf("cycle 1 stats = %+v, want Reviewed=1 AwaitingApproval=1", st)
	}
	var foundGateStatus bool
	for _, sc := range statuses.calls {
		if sc.sha == "bbb22223333" && sc.status.State == "pending" && strings.Contains(sc.status.Description, "/reviewd bbb2222") {
			foundGateStatus = true
		}
	}
	if !foundGateStatus {
		t.Fatalf("statuses = %+v, want pending status with /reviewd bbb2222", statuses.calls)
	}

	// Maintainer posts valid `/reviewd bbb2222` comment; engine fails transiently once then succeeds.
	comments.byPR[2] = append(comments.byPR[2], github.IssueComment{
		ID: 20, Author: "owner-user", AuthorAssociation: "OWNER", Body: "/reviewd bbb2222",
	})
	rev.failPR = map[int]error{2: errors.New("transient boom")}
	st = p.PollOnce(context.Background(), rlist)
	if st.Failed != 1 || st.AwaitingApproval != 0 {
		t.Fatalf("cycle 2 (transient fail after approval) stats = %+v, want Failed=1 AwaitingApproval=0", st)
	}
	callsAfterApproval := comments.calls
	// Cycle 3: retry of same head uses persisted approval without re-listing comments.
	rev.failPR = nil
	st = p.PollOnce(context.Background(), rlist)
	if st.Reviewed != 1 || comments.calls != callsAfterApproval {
		t.Fatalf("cycle 3 retry stats=%+v comment_calls=%d (want Reviewed=1, calls unchanged=%d)", st, comments.calls, callsAfterApproval)
	}

	// Cycle 4: external contributor pushes new commit ccc33334444 — old comment ID 20 must NOT unlock it.
	lister.prs["o/r"][1].HeadSHA = "ccc33334444"
	st = p.PollOnce(context.Background(), rlist)
	if st.AwaitingApproval != 1 || st.Reviewed != 0 {
		t.Fatalf("cycle 4 repush stats = %+v, want AwaitingApproval=1 Reviewed=0", st)
	}

	// Cycle 5: BypassGate=true (e.g. `reviewd once --pr 2`) reviews immediately.
	p.BypassGate = true
	st = p.PollOnce(context.Background(), rlist)
	if st.Reviewed != 1 || st.AwaitingApproval != 0 {
		t.Fatalf("cycle 5 bypass stats = %+v, want Reviewed=1 AwaitingApproval=0", st)
	}
}

func TestExternalGateCIOrCommentMode(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"ci_pending": {{Name: "test", Status: "in_progress"}},
		"ci_done":    {{Name: "test", Status: "completed", Conclusion: "success"}},
		"no_ci":      {},
	}}
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {
			{Number: 1, HeadSHA: "ci_pending", Author: "ext", AuthorAssociation: "NONE"},
			{Number: 2, HeadSHA: "ci_done", Author: "ext", AuthorAssociation: "NONE"},
			{Number: 3, HeadSHA: "no_ci", Author: "ext", AuthorAssociation: "NONE"},
		},
	}}
	rev := &fakeReviewer{}
	p := &Poller{
		Lister:               lister,
		Checks:               checks,
		Comments:             &fakeComments{byPR: map[int][]github.IssueComment{}},
		Store:                newStore(),
		Reviewer:             rev,
		WaitForChecks:        true,
		WaitForChecksTimeout: 5 * time.Minute,
		Now:                  func() time.Time { return now },
	}
	rlist := gatedRepo(config.ExternalPRTriggerCIOrComment, []string{"@owner"})

	// Cycle 1: ci_pending waits for CI, ci_done auto-reviews via completed CI, no_ci awaits /reviewd.
	st := p.PollOnce(context.Background(), rlist)
	if st.WaitingForChecks != 1 || st.Reviewed != 1 || st.AwaitingApproval != 1 {
		t.Fatalf("cycle 1 stats = %+v, want WaitingForChecks=1 Reviewed=1 AwaitingApproval=1", st)
	}
	// Even past WaitForChecksTimeout, ci_pending with 0 completed checks must NOT bypass the external gate.
	now = now.Add(30 * time.Minute)
	st = p.PollOnce(context.Background(), rlist)
	if st.WaitingForChecks != 1 || st.Reviewed != 0 || st.AwaitingApproval != 1 {
		t.Fatalf("cycle 2 after timeout stats = %+v, want ci_pending still waiting and no_ci awaiting approval", st)
	}

	// Even when WaitForChecks=false, ci_or_comment still holds when workflows are action_required.
	p2 := &Poller{
		Lister:        &fakeLister{prs: map[string][]github.PullRequest{"o/r": {{Number: 4, HeadSHA: "wf_wait", Author: "ext", AuthorAssociation: "NONE"}}}},
		Workflows:     &fakeWorkflows{waiting: map[string]bool{"wf_wait": true}},
		Checks:        &fakeChecks{runs: map[string][]github.CheckRun{"wf_wait": {{Name: "test", Status: "completed", Conclusion: "success"}}}},
		Comments:      &fakeComments{byPR: map[int][]github.IssueComment{}},
		Store:         newStore(),
		Reviewer:      &fakeReviewer{},
		WaitForChecks: false,
	}
	st = p2.PollOnce(context.Background(), rlist)
	if st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("ci_or_comment with WaitForChecks=false stats = %+v, want WaitingForChecks=1 Reviewed=0", st)
	}
}

func TestExternalGateFailsClosedOnCommentAPIError(t *testing.T) {
	rev := &fakeReviewer{}
	p := &Poller{
		Lister:   &fakeLister{prs: map[string][]github.PullRequest{"o/r": {{Number: 1, HeadSHA: "aaa1111", Author: "ext"}}}},
		Comments: &fakeComments{err: errors.New("github 502")},
		Store:    newStore(),
		Reviewer: rev,
	}
	st := p.PollOnce(context.Background(), gatedRepo(config.ExternalPRTriggerComment, []string{"@owner"}))
	if st.Reviewed != 0 || st.AwaitingApproval != 1 {
		t.Fatalf("comment error stats = %+v, want fail-closed (Reviewed=0 AwaitingApproval=1)", st)
	}
}

func TestExternalGateConcurrentDispatchRaceClean(t *testing.T) {
	led, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()

	prs := []github.PullRequest{
		{Number: 1, HeadSHA: "a1111111", Author: "maint", AuthorAssociation: "OWNER"},
		{Number: 2, HeadSHA: "b2222222", Author: "ext1", AuthorAssociation: "NONE"},
		{Number: 3, HeadSHA: "c3333333", Author: "ext2", AuthorAssociation: "FIRST_TIME_CONTRIBUTOR"},
		{Number: 4, HeadSHA: "d4444444", Author: "friend", AuthorAssociation: "CONTRIBUTOR"},
	}
	p := &Poller{
		Lister:        &fakeLister{prs: map[string][]github.PullRequest{"o/r": prs}},
		Workflows:     &fakeWorkflows{waiting: map[string]bool{"b2222222": true}},
		Checks:        &fakeChecks{runs: map[string][]github.CheckRun{}},
		Comments:      &fakeComments{byPR: map[int][]github.IssueComment{3: {{ID: 77, Author: "maint", AuthorAssociation: "OWNER", Body: "/reviewd"}}}},
		Triggers:      led,
		Statuses:      &fakeStatuses{},
		Store:         led,
		Reviewer:      &fakeReviewer{},
		WaitForChecks: true,
		MaxConcurrent: 4,
	}
	st := p.PollOnce(context.Background(), gatedRepo(config.ExternalPRTriggerComment, []string{"@owner", "friend"}))
	// PR #1 (owner), #3 (/reviewd), #4 (friend) review; PR #2 waits for workflow approval.
	if st.Reviewed != 3 || st.WaitingForChecks != 1 || st.AwaitingApproval != 0 {
		t.Fatalf("concurrent stats = %+v, want Reviewed=3 WaitingForChecks=1 AwaitingApproval=0", st)
	}
}
