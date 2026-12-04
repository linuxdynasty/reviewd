// Package ledger records which pull request head commits have been reviewed,
// so a restart or a new poll never reviews the same commit twice, and the
// findings each review reported, so recurring defects can be found.
//
// It is backed by SQLite through the pure-Go modernc driver, so the reviewd
// binary needs no cgo. A row is written only after a review was posted
// successfully; a failed review leaves no row and is retried on the next poll.
package ledger

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// ErrNotFound is returned by Get when no review matches.
var ErrNotFound = errors.New("ledger: review not found")

const schemaVersion = 3

const schema = `
CREATE TABLE IF NOT EXISTS reviews (
	repo_key    TEXT    NOT NULL,
	repo        TEXT    NOT NULL,
	pr          INTEGER NOT NULL,
	head_sha    TEXT    NOT NULL,
	review_id   TEXT    NOT NULL,
	engine      TEXT    NOT NULL,
	p0          INTEGER NOT NULL,
	p1          INTEGER NOT NULL,
	p2          INTEGER NOT NULL,
	reviewed_at TEXT    NOT NULL,
	PRIMARY KEY (repo_key, pr, head_sha)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS reviews_by_pr ON reviews (repo_key, pr);
CREATE TABLE IF NOT EXISTS trigger_approvals (
	repo_key    TEXT    NOT NULL,
	pr          INTEGER NOT NULL,
	comment_id  INTEGER NOT NULL,
	head_sha    TEXT    NOT NULL,
	approved_at TEXT    NOT NULL,
	PRIMARY KEY (repo_key, pr, comment_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS trigger_approvals_by_head ON trigger_approvals (repo_key, pr, head_sha);
CREATE TABLE IF NOT EXISTS findings (
	repo_key   TEXT    NOT NULL,
	pr         INTEGER NOT NULL,
	head_sha   TEXT    NOT NULL,
	severity   TEXT    NOT NULL,
	confidence TEXT    NOT NULL,
	class      TEXT    NOT NULL,
	dir        TEXT    NOT NULL,
	contract   TEXT    NOT NULL,
	title      TEXT    NOT NULL,
	posted_at  TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS findings_by_posted ON findings (posted_at);
`

// Entry is one completed review of one head commit.
type Entry struct {
	// Repo is "owner/name". Lookups ignore case.
	Repo string
	// PR is the pull request number.
	PR int
	// HeadSHA is the head commit that was reviewed.
	HeadSHA string
	// ReviewID is the GitHub review id, or "unknown" when it was not captured.
	ReviewID string
	// Engine is the reviewer engine that produced the review.
	Engine string
	// P0, P1 and P2 count the findings by severity.
	P0, P1, P2 int
	// ReviewedAt is when the review finished. Zero means now when recording.
	ReviewedAt time.Time
	// Findings are the findings the review reported. Record stores them with
	// the review; Get and Summary leave this empty.
	Findings []Finding
}

// Ledger is a handle on the review ledger database. It is safe for
// concurrent use.
type Ledger struct {
	db *sql.DB
}

// Open opens or creates the ledger database at path. It adds any missing table
// or index and raises an older stored schema version to the current one. A
// higher version, written by a later reviewd, is left as it is.
func Open(path string) (*Ledger, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open ledger: %w", err)
	}
	// One connection serializes writers inside this process; busy_timeout
	// covers a second process such as `reviewd status`.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create ledger schema: %w", err)
	}
	if err := raiseVersion(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Ledger{db: db}, nil
}

// raiseVersion stores schemaVersion unless the database already records that
// version or a later one.
func raiseVersion(db *sql.DB) error {
	var stored int
	if err := db.QueryRow("PRAGMA user_version").Scan(&stored); err != nil {
		return fmt.Errorf("read ledger version: %w", err)
	}
	if stored >= schemaVersion {
		return nil
	}
	if _, err := db.Exec("PRAGMA user_version = " + strconv.Itoa(schemaVersion)); err != nil {
		return fmt.Errorf("set ledger version: %w", err)
	}
	return nil
}

// Close releases the database.
func (l *Ledger) Close() error { return l.db.Close() }

func key(repo string) string { return strings.ToLower(repo) }

// Reviewed reports whether this exact head commit has been reviewed.
func (l *Ledger) Reviewed(ctx context.Context, repo string, pr int, sha string) (bool, error) {
	var one int
	err := l.db.QueryRowContext(ctx,
		`SELECT 1 FROM reviews WHERE repo_key = ? AND pr = ? AND head_sha = ?`,
		key(repo), pr, sha).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("query ledger: %w", err)
	}
	return true, nil
}

// HasPriorReview reports whether any head commit of the pull request has been
// reviewed. A new head commit with a prior review is a re-push.
func (l *Ledger) HasPriorReview(ctx context.Context, repo string, pr int) (bool, error) {
	var one int
	err := l.db.QueryRowContext(ctx,
		`SELECT 1 FROM reviews WHERE repo_key = ? AND pr = ? LIMIT 1`,
		key(repo), pr).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("query ledger: %w", err)
	}
	return true, nil
}

// Record stores a completed review and its findings in one transaction, so
// either all of it is on record or none of it is. Recording the same repo, PR
// and head commit again is a no-op: the first review and its findings stay.
func (l *Ledger) Record(ctx context.Context, e Entry) error {
	if e.ReviewedAt.IsZero() {
		e.ReviewedAt = time.Now()
	}
	// The pool holds one connection, so everything here must go through tx:
	// a call on l.db would wait for tx to end and never return.
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin record: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// The review is written first: a transaction that starts with a write
	// waits for another process instead of failing on a lock upgrade.
	fresh, err := l.insert(ctx, tx, e)
	if err != nil {
		return err
	}
	if fresh {
		if err := insertFindings(ctx, tx, e); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit record: %w", err)
	}
	return nil
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// insert returns true when a new row was written.
func (l *Ledger) insert(ctx context.Context, x execer, e Entry) (bool, error) {
	at := e.ReviewedAt
	if at.IsZero() {
		at = time.Now()
	}
	res, err := x.ExecContext(ctx,
		`INSERT OR IGNORE INTO reviews
		 (repo_key, repo, pr, head_sha, review_id, engine, p0, p1, p2, reviewed_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		key(e.Repo), e.Repo, e.PR, e.HeadSHA, e.ReviewID, e.Engine,
		e.P0, e.P1, e.P2, at.UTC().Format(time.RFC3339))
	if err != nil {
		return false, fmt.Errorf("record review: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("record review: %w", err)
	}
	return n > 0, nil
}

// Get returns the recorded review, or ErrNotFound.
func (l *Ledger) Get(ctx context.Context, repo string, pr int, sha string) (Entry, error) {
	var e Entry
	var at string
	err := l.db.QueryRowContext(ctx,
		`SELECT repo, pr, head_sha, review_id, engine, p0, p1, p2, reviewed_at
		 FROM reviews WHERE repo_key = ? AND pr = ? AND head_sha = ?`,
		key(repo), pr, sha).Scan(&e.Repo, &e.PR, &e.HeadSHA, &e.ReviewID, &e.Engine, &e.P0, &e.P1, &e.P2, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, fmt.Errorf("query ledger: %w", err)
	}
	if e.ReviewedAt, err = time.Parse(time.RFC3339, at); err != nil {
		return Entry{}, fmt.Errorf("ledger row has bad timestamp %q: %w", at, err)
	}
	return e, nil
}

// ImportResult counts what ImportTSV did with each input line.
type ImportResult struct {
	// Imported rows were new.
	Imported int
	// Duplicate rows were already in the ledger.
	Duplicate int
	// Skipped lines were malformed. Blank lines are not counted.
	Skipped int
}

// ImportTSV loads the legacy run.sh ledger: tab-separated pr, head sha,
// review id, RFC 3339 timestamp, one review per line. Every row is attributed
// to repo. Malformed lines are skipped and counted, never fatal, so one bad
// line cannot block a migration. The import is one transaction.
func (l *Ledger) ImportTSV(ctx context.Context, r io.Reader, repo string) (ImportResult, error) {
	var res ImportResult
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return res, fmt.Errorf("begin import: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 4 {
			res.Skipped++
			continue
		}
		pr, perr := strconv.Atoi(f[0])
		at, terr := time.Parse(time.RFC3339, f[3])
		if perr != nil || terr != nil || f[1] == "" {
			res.Skipped++
			continue
		}
		fresh, err := l.insert(ctx, tx, Entry{
			Repo: repo, PR: pr, HeadSHA: f[1], ReviewID: f[2],
			Engine: "imported", ReviewedAt: at,
		})
		if err != nil {
			return res, err
		}
		if fresh {
			res.Imported++
		} else {
			res.Duplicate++
		}
	}
	if err := sc.Err(); err != nil {
		return res, fmt.Errorf("read legacy ledger: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return res, fmt.Errorf("commit import: %w", err)
	}
	return res, nil
}

// Summary describes the ledger for the status command.
type Summary struct {
	// Total is the number of recorded reviews.
	Total int
	// Latest is the most recently recorded review. It is zero when Total is 0.
	Latest Entry
}

// Summary counts the recorded reviews and finds the most recent one.
func (l *Ledger) Summary(ctx context.Context) (Summary, error) {
	var s Summary
	if err := l.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM reviews`).Scan(&s.Total); err != nil {
		return Summary{}, fmt.Errorf("query ledger: %w", err)
	}
	if s.Total == 0 {
		return s, nil
	}
	var at string
	err := l.db.QueryRowContext(ctx,
		`SELECT repo, pr, head_sha, review_id, engine, p0, p1, p2, reviewed_at
		 FROM reviews ORDER BY reviewed_at DESC LIMIT 1`).
		Scan(&s.Latest.Repo, &s.Latest.PR, &s.Latest.HeadSHA, &s.Latest.ReviewID, &s.Latest.Engine,
			&s.Latest.P0, &s.Latest.P1, &s.Latest.P2, &at)
	if err != nil {
		return Summary{}, fmt.Errorf("query ledger: %w", err)
	}
	if s.Latest.ReviewedAt, err = time.Parse(time.RFC3339, at); err != nil {
		return Summary{}, fmt.Errorf("ledger row has bad timestamp %q: %w", at, err)
	}
	return s, nil
}
