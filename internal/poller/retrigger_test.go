package poller

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

func retriggerRepos(name string) []targets.Resolved {
	return []targets.Resolved{{
		FullName:       name,
		Engine:         "muse",
		TriggerAuthors: []string{"@owner", "@member", "@collaborator"},
	}}
}

func TestMaintainerCommentRetriggersAlreadyReviewedHead(t *testing.T) {
	led, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()

	baseTime := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	if err := led.Record(context.Background(), ledger.Entry{
		Repo: "o/r", PR: 10, HeadSHA: "aaa11112222", ReviewID: "100",
		Engine: "muse", P1: 1, ReviewedAt: baseTime,
	}); err != nil {
		t.Fatal(err)
	}

	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {{
			Number: 10, HeadSHA: "aaa11112222", Author: "dev", AuthorAssociation: "MEMBER",
			UpdatedAt: baseTime,
		}},
	}}
	comments := &fakeComments{byPR: map[int][]github.IssueComment{
		10: {
			// Pre-review /reviewd comment must never trigger a re-review.
			{ID: 5, Author: "owner-user", AuthorAssociation: "OWNER", Body: "/reviewd", CreatedAt: baseTime.Add(-2 * time.Minute)},
		},
	}}
	statuses := &fakeStatuses{}
	rev := &fakeReviewer{result: Result{ReviewID: "200"}}
	p := &Poller{
		Lister:   lister,
		Comments: comments,
		Triggers: led,
		Statuses: statuses,
		Store:    led,
		Reviewer: rev,
	}

	// Cycle 1: UpdatedAt before ReviewedAt -> 0 ListIssueComments calls, skipped.
	lister.prs["o/r"][0].UpdatedAt = baseTime.Add(-10 * time.Second)
	st := p.PollOnce(context.Background(), retriggerRepos("o/r"))
	if st.AlreadyReviewed != 1 || st.Reviewed != 0 || comments.calls != 0 {
		t.Fatalf("cycle 1 (quiet PR): stats=%+v comment_calls=%d, want AlreadyReviewed=1 calls=0", st, comments.calls)
	}

	// Cycle 2: untrusted author / wrong-SHA / quoted /reviewd comments advance UpdatedAt ->
	// checks comments once, does NOT retrigger, and caches UpdatedAt so cycle 3 makes 0 calls.
	t1 := baseTime.Add(1 * time.Minute)
	lister.prs["o/r"][0].UpdatedAt = t1
	comments.byPR[10] = append(comments.byPR[10],
		github.IssueComment{ID: 15, Author: "stranger", AuthorAssociation: "FIRST_TIME_CONTRIBUTOR", Body: "/reviewd", CreatedAt: t1},
		github.IssueComment{ID: 16, Author: "owner-user", AuthorAssociation: "OWNER", Body: "/reviewd deadbee", CreatedAt: t1},
		github.IssueComment{ID: 17, Author: "owner-user", AuthorAssociation: "OWNER", Body: "> /reviewd", CreatedAt: t1},
	)
	st = p.PollOnce(context.Background(), retriggerRepos("o/r"))
	if st.AlreadyReviewed != 1 || st.Reviewed != 0 || comments.calls != 1 {
		t.Fatalf("cycle 2 (non-trigger comments): stats=%+v calls=%d, want AlreadyReviewed=1 calls=1", st, comments.calls)
	}
	st = p.PollOnce(context.Background(), retriggerRepos("o/r"))
	if st.AlreadyReviewed != 1 || st.Reviewed != 0 || comments.calls != 1 {
		t.Fatalf("cycle 3 (unchanged UpdatedAt): stats=%+v calls=%d, want cached calls=1", st, comments.calls)
	}

	// Cycle 4: maintainer posts `/reviewd aaa1111`; engine fails transiently ->
	// comment ID 20 must NOT be consumed yet so cycle 5 retries and succeeds.
	t2 := baseTime.Add(2 * time.Minute)
	lister.prs["o/r"][0].UpdatedAt = t2
	comments.byPR[10] = append(comments.byPR[10], github.IssueComment{
		ID: 20, Author: "owner-user", AuthorAssociation: "OWNER", Body: "/reviewd aaa1111", CreatedAt: t2,
	})
	rev.failPR = map[int]error{10: errors.New("transient boom")}
	st = p.PollOnce(context.Background(), retriggerRepos("o/r"))
	if st.Failed != 1 || st.Reviewed != 0 {
		t.Fatalf("cycle 4 (transient fail on retrigger): stats=%+v, want Failed=1 Reviewed=0", st)
	}
	if maxID, err := led.MaxTriggerCommentID(context.Background(), "o/r", 10); err != nil || maxID != 0 {
		t.Fatalf("after failed retrigger MaxTriggerCommentID = (%d, %v), want (0, nil)", maxID, err)
	}

	// Cycle 5: retry succeeds, publishes updated success status, and records comment ID 20.
	rev.failPR = nil
	st = p.PollOnce(context.Background(), retriggerRepos("o/r"))
	if st.Reviewed != 1 || st.Failed != 0 {
		t.Fatalf("cycle 5 (retrigger retry): stats=%+v, want Reviewed=1", st)
	}
	lastJob := rev.jobs[len(rev.jobs)-1]
	if !lastJob.Rereview || !lastJob.Recorded || lastJob.RetriggerCommentID != 20 {
		t.Fatalf("job = %+v, want Rereview=true Recorded=true RetriggerCommentID=20", lastJob)
	}
	if maxID, err := led.MaxTriggerCommentID(context.Background(), "o/r", 10); err != nil || maxID != 20 {
		t.Fatalf("after successful retrigger MaxTriggerCommentID = (%d, %v), want (20, nil)", maxID, err)
	}
	var sawSuccess bool
	for _, sc := range statuses.calls {
		if sc.sha == "aaa11112222" && sc.status.State == "success" && sc.status.TargetURL == "https://github.com/o/r/pull/10#pullrequestreview-200" {
			sawSuccess = true
		}
	}
	if !sawSuccess {
		t.Fatalf("statuses = %+v, want updated success status pointing to review 200", statuses.calls)
	}

	// Cycle 6: simulate daemon restart with fresh Poller on the same ledger ->
	// comment ID 20 is already consumed and must NOT retrigger.
	p2 := &Poller{
		Lister:   lister,
		Comments: comments,
		Triggers: led,
		Statuses: statuses,
		Store:    led,
		Reviewer: rev,
	}
	st = p2.PollOnce(context.Background(), retriggerRepos("o/r"))
	if st.AlreadyReviewed != 1 || st.Reviewed != 0 {
		t.Fatalf("cycle 6 (post-restart): stats=%+v, want AlreadyReviewed=1 Reviewed=0", st)
	}

	// Cycle 7: a newer maintainer `/reviewd` comment (ID 30) triggers another re-review.
	t3 := baseTime.Add(5 * time.Minute)
	lister.prs["o/r"][0].UpdatedAt = t3
	comments.byPR[10] = append(comments.byPR[10], github.IssueComment{
		ID: 30, Author: "member-user", AuthorAssociation: "MEMBER", Body: "/reviewd", CreatedAt: t3,
	})
	rev.result = Result{ReviewID: "300"}
	st = p2.PollOnce(context.Background(), retriggerRepos("o/r"))
	if st.Reviewed != 1 {
		t.Fatalf("cycle 7 (second retrigger): stats=%+v, want Reviewed=1", st)
	}
	if maxID, err := led.MaxTriggerCommentID(context.Background(), "o/r", 10); err != nil || maxID != 30 {
		t.Fatalf("MaxTriggerCommentID = (%d, %v), want (30, nil)", maxID, err)
	}
}

func TestMaintainerRetriggerRespectsWaitForChecks(t *testing.T) {
	led, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()

	baseTime := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	if err := led.Record(context.Background(), ledger.Entry{
		Repo: "o/r", PR: 11, HeadSHA: "bbb22223333", ReviewID: "101",
		Engine: "muse", P1: 1, ReviewedAt: baseTime,
	}); err != nil {
		t.Fatal(err)
	}

	t1 := baseTime.Add(2 * time.Minute)
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {{Number: 11, HeadSHA: "bbb22223333", UpdatedAt: t1}},
	}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"bbb22223333": {{Name: "go-core", Status: "in_progress"}},
	}}
	comments := &fakeComments{byPR: map[int][]github.IssueComment{
		11: {{ID: 40, Author: "owner-user", AuthorAssociation: "OWNER", Body: "/reviewd", CreatedAt: t1}},
	}}
	rev := &fakeReviewer{result: Result{ReviewID: "201"}}
	p := &Poller{
		Lister:        lister,
		Checks:        checks,
		Comments:      comments,
		Triggers:      led,
		Store:         led,
		Reviewer:      rev,
		WaitForChecks: true,
	}

	// Cycle 1: CI is still in progress -> waits without consuming comment ID 40.
	st := p.PollOnce(context.Background(), retriggerRepos("o/r"))
	if st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("cycle 1 stats = %+v, want WaitingForChecks=1 Reviewed=0", st)
	}

	// Cycle 2: CI completes -> dispatches and consumes comment ID 40.
	checks.runs["bbb22223333"][0] = github.CheckRun{Name: "go-core", Status: "completed", Conclusion: "success"}
	st = p.PollOnce(context.Background(), retriggerRepos("o/r"))
	if st.Reviewed != 1 || st.WaitingForChecks != 0 {
		t.Fatalf("cycle 2 stats = %+v, want Reviewed=1 WaitingForChecks=0", st)
	}
	if maxID, err := led.MaxTriggerCommentID(context.Background(), "o/r", 11); err != nil || maxID != 40 {
		t.Fatalf("MaxTriggerCommentID = (%d, %v), want (40, nil)", maxID, err)
	}
}

func TestMaintainerRetriggerEdgeCases(t *testing.T) {
	t.Run("comment API error does not cache UpdatedAt and retries cleanly", func(t *testing.T) {
		led, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer led.Close()

		baseTime := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		if err := led.Record(context.Background(), ledger.Entry{
			Repo: "o/r", PR: 12, HeadSHA: "ccc33334444", ReviewID: "102",
			Engine: "muse", ReviewedAt: baseTime,
		}); err != nil {
			t.Fatal(err)
		}

		t1 := baseTime.Add(2 * time.Minute)
		lister := &fakeLister{prs: map[string][]github.PullRequest{
			"o/r": {{Number: 12, HeadSHA: "ccc33334444", UpdatedAt: t1}},
		}}
		comments := &fakeComments{
			byPR: map[int][]github.IssueComment{
				12: {{ID: 50, Author: "owner-user", AuthorAssociation: "OWNER", Body: "/reviewd", CreatedAt: t1}},
			},
			err: errors.New("github 502"),
		}
		rev := &fakeReviewer{result: Result{ReviewID: "202"}}
		p := &Poller{
			Lister: lister, Comments: comments, Triggers: led, Store: led, Reviewer: rev,
		}

		st := p.PollOnce(context.Background(), retriggerRepos("o/r"))
		if st.AlreadyReviewed != 1 || st.Reviewed != 0 {
			t.Fatalf("error cycle stats = %+v, want AlreadyReviewed=1 Reviewed=0", st)
		}

		comments.err = nil
		st = p.PollOnce(context.Background(), retriggerRepos("o/r"))
		if st.Reviewed != 1 {
			t.Fatalf("recovery cycle stats = %+v, want Reviewed=1", st)
		}
	})

	t.Run("newer retrigger comment resets exhausted failure budget and PR close cleans state", func(t *testing.T) {
		led, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer led.Close()

		baseTime := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		if err := led.Record(context.Background(), ledger.Entry{
			Repo: "o/r", PR: 13, HeadSHA: "ddd44445555", ReviewID: "103",
			Engine: "muse", ReviewedAt: baseTime,
		}); err != nil {
			t.Fatal(err)
		}

		t1 := baseTime.Add(2 * time.Minute)
		lister := &fakeLister{prs: map[string][]github.PullRequest{
			"o/r": {{Number: 13, HeadSHA: "ddd44445555", UpdatedAt: t1}},
		}}
		comments := &fakeComments{byPR: map[int][]github.IssueComment{
			13: {{ID: 60, Author: "owner-user", AuthorAssociation: "OWNER", Body: "/reviewd", CreatedAt: t1}},
		}}
		rev := &fakeReviewer{result: Result{ReviewID: "203"}, failPR: map[int]error{13: errors.New("boom")}}
		p := &Poller{
			Lister: lister, Comments: comments, Triggers: led, Store: led, Reviewer: rev, MaxAttempts: 1,
		}

		// First retrigger comment fails and exhausts MaxAttempts=1.
		if st := p.PollOnce(context.Background(), retriggerRepos("o/r")); st.Failed != 1 {
			t.Fatalf("attempt 1 stats = %+v, want Failed=1", st)
		}
		if st := p.PollOnce(context.Background(), retriggerRepos("o/r")); st.GivenUp != 1 {
			t.Fatalf("attempt 2 stats = %+v, want GivenUp=1", st)
		}

		// Newer retrigger comment ID 61 resets the failure budget and succeeds.
		t2 := baseTime.Add(4 * time.Minute)
		lister.prs["o/r"][0].UpdatedAt = t2
		comments.byPR[13] = append(comments.byPR[13], github.IssueComment{
			ID: 61, Author: "owner-user", AuthorAssociation: "OWNER", Body: "/reviewd", CreatedAt: t2,
		})
		rev.failPR = nil
		if st := p.PollOnce(context.Background(), retriggerRepos("o/r")); st.Reviewed != 1 {
			t.Fatalf("newer comment stats = %+v, want Reviewed=1", st)
		}

		// PR closes -> forgetUnseen evicts retrigger maps.
		lister.prs["o/r"] = nil
		p.PollOnce(context.Background(), retriggerRepos("o/r"))
		p.mu.Lock()
		checkedLen, attemptLen := len(p.lastRetriggerCheck), len(p.retriggerAttemptID)
		p.mu.Unlock()
		if checkedLen != 0 || attemptLen != 0 {
			t.Errorf("after PR close: lastRetriggerCheck=%d retriggerAttemptID=%d, want 0, 0", checkedLen, attemptLen)
		}
	})

	t.Run("retrigger resets stale firstPending after timeout-bypassed initial review", func(t *testing.T) {
		led, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer led.Close()

		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		lister := &fakeLister{prs: map[string][]github.PullRequest{
			"o/r": {{Number: 14, HeadSHA: "eee55556666", UpdatedAt: now}},
		}}
		checks := &fakeChecks{runs: map[string][]github.CheckRun{
			"eee55556666": {{Name: "go-core", Status: "in_progress"}},
		}}
		comments := &fakeComments{byPR: map[int][]github.IssueComment{}}
		rev := &fakeReviewer{result: Result{ReviewID: "104"}}
		p := &Poller{
			Lister:               lister,
			Checks:               checks,
			Comments:             comments,
			Triggers:             led,
			Store:                led,
			Reviewer:             rev,
			WaitForChecks:        true,
			WaitForChecksTimeout: 10 * time.Minute,
			Now:                  func() time.Time { return now },
		}

		// Initial review waits, then times out and dispatches with go-core still pending.
		if st := p.PollOnce(context.Background(), retriggerRepos("o/r")); st.WaitingForChecks != 1 {
			t.Fatalf("t=0 stats = %+v, want WaitingForChecks=1", st)
		}
		now = now.Add(11 * time.Minute)
		if st := p.PollOnce(context.Background(), retriggerRepos("o/r")); st.Reviewed != 1 {
			t.Fatalf("t=11m timeout stats = %+v, want Reviewed=1", st)
		}

		// Maintainer comments /reviewd while go-core is still running -> must get a fresh wait window.
		entry, err := led.Get(context.Background(), "o/r", 14, "eee55556666")
		if err != nil {
			t.Fatal(err)
		}
		commentAt := entry.ReviewedAt.Add(1 * time.Minute)
		now = now.Add(1 * time.Minute)
		lister.prs["o/r"][0].UpdatedAt = commentAt
		comments.byPR[14] = []github.IssueComment{
			{ID: 70, Author: "owner-user", AuthorAssociation: "OWNER", Body: "/reviewd", CreatedAt: commentAt},
		}
		if st := p.PollOnce(context.Background(), retriggerRepos("o/r")); st.WaitingForChecks != 1 || st.Reviewed != 0 {
			t.Fatalf("retrigger while CI pending stats = %+v, want fresh wait (WaitingForChecks=1 Reviewed=0)", st)
		}
		if maxID, err := led.MaxTriggerCommentID(context.Background(), "o/r", 14); err != nil || maxID != 0 {
			t.Fatalf("comment ID 70 must not be consumed while waiting: maxID=%d err=%v", maxID, err)
		}

		// Once go-core finishes, retrigger dispatches and consumes ID 70.
		checks.runs["eee55556666"][0] = github.CheckRun{Name: "go-core", Status: "completed", Conclusion: "success"}
		rev.result = Result{ReviewID: "204"}
		if st := p.PollOnce(context.Background(), retriggerRepos("o/r")); st.Reviewed != 1 {
			t.Fatalf("after CI green stats = %+v, want Reviewed=1", st)
		}
		if maxID, err := led.MaxTriggerCommentID(context.Background(), "o/r", 14); err != nil || maxID != 70 {
			t.Fatalf("MaxTriggerCommentID = (%d, %v), want (70, nil)", maxID, err)
		}
	})

	t.Run("same-second retrigger comment is not silently dropped", func(t *testing.T) {
		led, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer led.Close()

		sameSec := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		if err := led.Record(context.Background(), ledger.Entry{
			Repo: "o/r", PR: 15, HeadSHA: "fff66667777", ReviewID: "105",
			Engine: "muse", ReviewedAt: sameSec,
		}); err != nil {
			t.Fatal(err)
		}
		lister := &fakeLister{prs: map[string][]github.PullRequest{
			"o/r": {{Number: 15, HeadSHA: "fff66667777", UpdatedAt: sameSec}},
		}}
		comments := &fakeComments{byPR: map[int][]github.IssueComment{
			15: {{ID: 80, Author: "owner-user", AuthorAssociation: "OWNER", Body: "/reviewd", CreatedAt: sameSec}},
		}}
		rev := &fakeReviewer{result: Result{ReviewID: "205"}}
		p := &Poller{
			Lister: lister, Comments: comments, Triggers: led, Store: led, Reviewer: rev,
		}
		if st := p.PollOnce(context.Background(), retriggerRepos("o/r")); st.Reviewed != 1 {
			t.Fatalf("same-second comment stats = %+v, want Reviewed=1", st)
		}
	})
}
