package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// TriggerApproved reports whether this exact pull request head commit already
// has a recorded maintainer trigger approval.
func (l *Ledger) TriggerApproved(ctx context.Context, repo string, pr int, sha string) (bool, error) {
	var one int
	err := l.db.QueryRowContext(ctx,
		`SELECT 1 FROM trigger_approvals WHERE repo_key = ? AND pr = ? AND head_sha = ? LIMIT 1`,
		key(repo), pr, sha).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("query trigger approval: %w", err)
	}
	return true, nil
}

// MaxTriggerCommentID returns the highest comment id already consumed to
// approve any head commit of this pull request, or 0 when none exists.
func (l *Ledger) MaxTriggerCommentID(ctx context.Context, repo string, pr int) (int64, error) {
	var maxID int64
	err := l.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(comment_id), 0) FROM trigger_approvals WHERE repo_key = ? AND pr = ?`,
		key(repo), pr).Scan(&maxID)
	if err != nil {
		return 0, fmt.Errorf("query max trigger comment id: %w", err)
	}
	return maxID, nil
}

// RecordTriggerApproval binds commentID to this exact pull request head commit.
// It returns true when a new approval row was inserted and false when commentID
// was already recorded for this pull request.
func (l *Ledger) RecordTriggerApproval(ctx context.Context, repo string, pr int, sha string, commentID int64) (bool, error) {
	res, err := l.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO trigger_approvals
		 (repo_key, pr, comment_id, head_sha, approved_at)
		 VALUES (?, ?, ?, ?, ?)`,
		key(repo), pr, commentID, sha, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return false, fmt.Errorf("record trigger approval: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("record trigger approval: %w", err)
	}
	return n > 0, nil
}
