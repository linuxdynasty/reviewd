package ledger

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestTriggerApprovalsRoundTripAndReplayProtection(t *testing.T) {
	ctx := context.Background()
	l, path := open(t)

	if ok, err := l.TriggerApproved(ctx, "o/r", 7, "aaa1111"); err != nil || ok {
		t.Fatalf("before approval = %v, %v; want false, nil", ok, err)
	}
	if maxID, err := l.MaxTriggerCommentID(ctx, "o/r", 7); err != nil || maxID != 0 {
		t.Fatalf("initial MaxTriggerCommentID = %d, %v; want 0, nil", maxID, err)
	}
	inserted, err := l.RecordTriggerApproval(ctx, "O/R", 7, "aaa1111", 500)
	if err != nil || !inserted {
		t.Fatalf("RecordTriggerApproval() = %v, %v; want true, nil", inserted, err)
	}
	// Duplicate comment id on same PR is ignored and cannot be rebound to another SHA.
	inserted, err = l.RecordTriggerApproval(ctx, "o/r", 7, "bbb2222", 500)
	if err != nil || inserted {
		t.Fatalf("duplicate RecordTriggerApproval() = %v, %v; want false, nil", inserted, err)
	}
	if ok, err := l.TriggerApproved(ctx, "o/r", 7, "aaa1111"); err != nil || !ok {
		t.Fatalf("TriggerApproved(aaa1111) = %v, %v; want true, nil", ok, err)
	}
	if ok, err := l.TriggerApproved(ctx, "o/r", 7, "bbb2222"); err != nil || ok {
		t.Fatalf("TriggerApproved(bbb2222) = %v, %v; want false, nil", ok, err)
	}
	if maxID, err := l.MaxTriggerCommentID(ctx, "o/r", 7); err != nil || maxID != 500 {
		t.Fatalf("MaxTriggerCommentID = %d, %v; want 500, nil", maxID, err)
	}
	// Persists across reopen.
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatalf("reopen error = %v", err)
	}
	defer again.Close()
	if ok, err := again.TriggerApproved(ctx, "o/r", 7, "aaa1111"); err != nil || !ok {
		t.Fatalf("after reopen TriggerApproved = %v, %v; want true, nil", ok, err)
	}
	if maxID, err := again.MaxTriggerCommentID(ctx, "o/r", 7); err != nil || maxID != 500 {
		t.Fatalf("after reopen MaxTriggerCommentID = %d, %v; want 500, nil", maxID, err)
	}
}

func TestOpenUpgradesV1LedgerWithoutLosingReviews(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v1.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
CREATE TABLE reviews (
	repo_key TEXT NOT NULL, repo TEXT NOT NULL, pr INTEGER NOT NULL,
	head_sha TEXT NOT NULL, review_id TEXT NOT NULL, engine TEXT NOT NULL,
	p0 INTEGER NOT NULL, p1 INTEGER NOT NULL, p2 INTEGER NOT NULL, reviewed_at TEXT NOT NULL,
	PRIMARY KEY (repo_key, pr, head_sha)
) WITHOUT ROWID;
INSERT INTO reviews VALUES ('o/r','o/r',1,'sha1','r1','muse',0,0,0,'2026-10-01T00:00:00Z');
PRAGMA user_version = 1;`)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	l, err := Open(path)
	if err != nil {
		t.Fatalf("Open(v1) error = %v", err)
	}
	defer l.Close()
	if ok, err := l.Reviewed(ctx, "o/r", 1, "sha1"); err != nil || !ok {
		t.Fatalf("existing review lost after upgrade: %v, %v", ok, err)
	}
	if ok, err := l.RecordTriggerApproval(ctx, "o/r", 2, "sha2", 10); err != nil || !ok {
		t.Fatalf("trigger_approvals table unusable after v1 upgrade: %v, %v", ok, err)
	}
}
