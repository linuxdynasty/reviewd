package app

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestRereviewPostsAgainOnAHeadTheLedgerAlreadyHasAndLeavesTheLedgerAlone(t *testing.T) {
	e := newEnv(t)
	first, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := first.Once(context.Background()); err != nil || st.Reviewed != 1 {
		t.Fatalf("first Once() = %+v, %v", st, err)
	}
	first.Close()
	if got := ledgerTotal(t, e.state); got != 1 {
		t.Fatalf("ledger rows after the first review = %d, want 1", got)
	}

	e.opts.Rereview = true
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	st, err := a.Once(context.Background())
	if err != nil || st.Reviewed != 1 {
		t.Fatalf("rereview Once() = %+v, %v", st, err)
	}
	if reviews, _ := e.gh.snapshot(); len(reviews) != 2 {
		t.Errorf("posted %d reviews, want 2: a re-review must not be skipped", len(reviews))
	}
	if got := ledgerTotal(t, e.state); got != 1 {
		t.Errorf("ledger rows = %d, want 1: the head's first review stays the record", got)
	}
}

func TestRereviewOfAHeadWithOnlyAPostedMarkerRecordsIt(t *testing.T) {
	// A review is on GitHub but the ledger has no row for the head, for instance
	// because the ledger write failed after the post. Without a row the daemon
	// would skip the head by its marker and never count the review.
	e := newEnv(t)
	e.gh.reviewsJSON = `[{"id":31,"state":"COMMENTED","body":"earlier\n\n<!-- reviewd:head=` + e.gh.headSHA + ` -->","commit_id":"` + e.gh.headSHA + `","user":{"login":"reviewd-bot"}}]`
	e.opts.Rereview = true
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	st, err := a.Once(context.Background())
	if err != nil || st.Reviewed != 1 {
		t.Fatalf("Once() = %+v, %v", st, err)
	}
	if reviews, _ := e.gh.snapshot(); len(reviews) != 1 {
		t.Errorf("posted %d reviews, want 1: a re-review must not be skipped for the earlier marker", len(reviews))
	}
	if got := ledgerTotal(t, e.state); got != 1 {
		t.Errorf("ledger rows = %d, want 1: this head had no row, so the review just posted is its record", got)
	}
}

func TestEveryLogRecordFromTheAppIsGuardedAgainstTheToken(t *testing.T) {
	// The reviewer, the poller and the workspace manager all log through the
	// logger the app builds, so one wrapper there covers a call site nobody
	// guarded one by one.
	e := newEnv(t)
	var buf bytes.Buffer
	e.opts.Log = slog.New(slog.NewTextHandler(&buf, nil))
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	a.opts.Log.Info("a record", "path", "dir/"+testToken, "ok", "kept")
	if strings.Contains(buf.String(), testToken) {
		t.Errorf("the token reached the log:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "ok=kept") {
		t.Errorf("an unrelated value was dropped:\n%s", buf.String())
	}
}
