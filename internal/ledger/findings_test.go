package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func finding(class, dir, contract string) Finding {
	return Finding{Severity: "P1", Confidence: "high", Class: class, Dir: dir, Contract: contract, Title: "title of " + contract}
}

func withFindings(repo string, pr int, sha string, at time.Time, fs ...Finding) Entry {
	e := entry(repo, pr, sha)
	e.ReviewedAt = at
	e.Findings = fs
	return e
}

func count(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

var day = time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)

func TestRecordStoresEveryColumnOfEachFinding(t *testing.T) {
	l, _ := open(t)
	f := Finding{Severity: "P2", Confidence: "medium", Class: "  False-Green-Proof ", Dir: "internal/x", Contract: "must assert", Title: "Asserts nothing"}
	if err := l.Record(context.Background(), withFindings("O/R", 7, "aaa", day, f)); err != nil {
		t.Fatal(err)
	}
	var got [10]string
	err := l.db.QueryRow(`SELECT repo_key, pr, head_sha, severity, confidence, class, dir, contract, title, posted_at FROM findings`).
		Scan(&got[0], &got[1], &got[2], &got[3], &got[4], &got[5], &got[6], &got[7], &got[8], &got[9])
	if err != nil {
		t.Fatal(err)
	}
	want := [10]string{"o/r", "7", "aaa", "P2", "medium", "false-green-proof", "internal/x", "must assert", "Asserts nothing", "2026-10-23T12:00:00Z"}
	if got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

func TestAFailedFindingWriteLeavesNoReviewAndNoFindings(t *testing.T) {
	ctx := context.Background()
	l, _ := open(t)
	// The second finding fails, after the review row and the first finding.
	if _, err := l.db.Exec(`CREATE TRIGGER boom BEFORE INSERT ON findings WHEN NEW.contract = 'boom'
		BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	e := withFindings("o/r", 7, "aaa", day, finding("c", "d", "fine"), finding("c", "d", "boom"))
	if err := l.Record(ctx, e); err == nil {
		t.Fatal("Record() succeeded although a finding could not be written")
	}
	if r, f := count(t, l.db, "reviews"), count(t, l.db, "findings"); r != 0 || f != 0 {
		t.Fatalf("reviews = %d, findings = %d; want nothing written, so the head is retried", r, f)
	}
	if _, err := l.db.Exec(`DROP TRIGGER boom`); err != nil {
		t.Fatal(err)
	}
	if err := l.Record(ctx, e); err != nil {
		t.Fatalf("retry Record() error = %v", err)
	}
	if r, f := count(t, l.db, "reviews"), count(t, l.db, "findings"); r != 1 || f != 2 {
		t.Errorf("after the retry reviews = %d, findings = %d; want 1 and 2", r, f)
	}
}

func TestRecordingAHeadAgainKeepsTheFirstFindings(t *testing.T) {
	ctx := context.Background()
	l, _ := open(t)
	first := withFindings("o/r", 7, "aaa", day, finding("c", "d", "first"))
	second := withFindings("O/R", 7, "aaa", day, finding("c", "d", "second"), finding("c", "d", "third"))
	for _, e := range []Entry{first, second, first} {
		if err := l.Record(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	var contract string
	if err := l.db.QueryRow(`SELECT group_concat(contract) FROM findings`).Scan(&contract); err != nil {
		t.Fatal(err)
	}
	if contract != "first" {
		t.Errorf("findings = %q, want only the first record's", contract)
	}
}

func TestARecordWithoutFindingsIsNotBackfilledLater(t *testing.T) {
	ctx := context.Background()
	l, _ := open(t)
	if err := l.Record(ctx, entry("o/r", 7, "aaa")); err != nil {
		t.Fatal(err)
	}
	if err := l.Record(ctx, withFindings("o/r", 7, "aaa", day, finding("c", "d", "late"))); err != nil {
		t.Fatal(err)
	}
	if n := count(t, l.db, "findings"); n != 0 {
		t.Errorf("findings = %d, want 0: the first record stays", n)
	}
}

// Two handles stand for the daemon and a second reviewd process.
func TestConcurrentRecordsFromTwoHandlesWriteEachHeadOnce(t *testing.T) {
	ctx := context.Background()
	l, path := open(t)
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := 0; i < 20; i++ {
		for _, h := range []*Ledger{l, other} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- h.Record(ctx, withFindings("o/r", i%5, "sha", day, finding("c", "d", "a"), finding("c", "d", "b")))
			}()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent Record() error = %v", err)
		}
	}
	if r, f := count(t, l.db, "reviews"), count(t, l.db, "findings"); r != 5 || f != 10 {
		t.Errorf("reviews = %d, findings = %d; want 5 and 10", r, f)
	}
}

// v2Schema is the schema as released before findings, kept literally so the
// migration is tested against what is really on disk.
const v2Schema = `
CREATE TABLE reviews (
	repo_key TEXT NOT NULL, repo TEXT NOT NULL, pr INTEGER NOT NULL, head_sha TEXT NOT NULL,
	review_id TEXT NOT NULL, engine TEXT NOT NULL, p0 INTEGER NOT NULL, p1 INTEGER NOT NULL,
	p2 INTEGER NOT NULL, reviewed_at TEXT NOT NULL,
	PRIMARY KEY (repo_key, pr, head_sha)
) WITHOUT ROWID;
CREATE INDEX reviews_by_pr ON reviews (repo_key, pr);
CREATE TABLE trigger_approvals (
	repo_key TEXT NOT NULL, pr INTEGER NOT NULL, comment_id INTEGER NOT NULL,
	head_sha TEXT NOT NULL, approved_at TEXT NOT NULL,
	PRIMARY KEY (repo_key, pr, comment_id)
) WITHOUT ROWID;
CREATE INDEX trigger_approvals_by_head ON trigger_approvals (repo_key, pr, head_sha);
INSERT INTO reviews VALUES ('o/r','O/R',7,'aaa','9','muse',0,1,0,'2026-10-01T00:00:00Z');
INSERT INTO trigger_approvals VALUES ('o/r',7,11,'aaa','2026-10-01T00:00:00Z');
PRAGMA user_version = 2;
`

func TestOpenMigratesAVersion2LedgerAndCanBeRepeated(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ledger.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(v2Schema); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	for pass := 1; pass <= 2; pass++ {
		l, err := Open(path)
		if err != nil {
			t.Fatalf("pass %d: Open() error = %v", pass, err)
		}
		var version int
		if err := l.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 3 {
			t.Errorf("pass %d: user_version = %d, %v; want 3", pass, version, err)
		}
		old, err := l.Get(ctx, "o/r", 7, "aaa")
		if err != nil || old.ReviewID != "9" || old.P1 != 1 {
			t.Errorf("pass %d: old review = %+v, %v; want it kept", pass, old, err)
		}
		if ok, err := l.TriggerApproved(ctx, "o/r", 7, "aaa"); err != nil || !ok {
			t.Errorf("pass %d: trigger approval = %v, %v; want it kept", pass, ok, err)
		}
		// The first pass writes the new head, the second finds it again.
		if err := l.Record(ctx, withFindings("o/r", 8, "bbb", day, finding("c", "d", "new"))); err != nil {
			t.Fatalf("pass %d: Record() error = %v", pass, err)
		}
		if n := count(t, l.db, "findings"); n != 1 {
			t.Errorf("pass %d: findings = %d, want 1", pass, n)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func userVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	return v
}

func TestOpenNeverLowersTheStoredVersion(t *testing.T) {
	l, path := open(t)
	if v := userVersion(t, l.db); v != 3 {
		t.Fatalf("a new ledger has user_version %d, want 3", v)
	}
	// A later reviewd has raised the version.
	if _, err := l.db.Exec(`PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}
	for pass := 1; pass <= 2; pass++ {
		again, err := Open(path)
		if err != nil {
			t.Fatalf("pass %d: Open() error = %v", pass, err)
		}
		if v := userVersion(t, again.db); v != 4 {
			t.Errorf("pass %d: user_version = %d, want 4 kept", pass, v)
		}
		if err := again.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func record(t *testing.T, l *Ledger, entries ...Entry) {
	t.Helper()
	for _, e := range entries {
		if err := l.Record(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRecurrencesGroupsByRepoClassAndDirectory(t *testing.T) {
	l, _ := open(t)
	record(t, l,
		withFindings("o/r", 1, "a", day, finding("leak", "internal/a", "close it"), finding("race", "internal/a", "lock it")),
		withFindings("O/R", 2, "b", day.Add(time.Hour), finding("Leak", "internal/a", "close it"), finding("leak", "internal/b", "other dir")),
		withFindings("o/r", 3, "c", day.Add(2*time.Hour), finding("leak", "internal/a", "defer close")),
		withFindings("o/other", 4, "d", day, finding("leak", "internal/a", "other repo")),
	)
	got, err := l.Recurrences(context.Background(), RecurrenceQuery{Min: 2})
	if err != nil {
		t.Fatal(err)
	}
	want := []Recurrence{{
		Repo: "o/r", Class: "leak", Dir: "internal/a", Count: 3, PRs: 3,
		LastSeen: day.Add(2 * time.Hour), Contracts: []string{"defer close", "close it"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Recurrences() = %+v, want %+v", got, want)
	}
}

func TestRecurrencesFiltersByRepoWindowAndMinimum(t *testing.T) {
	l, _ := open(t)
	record(t, l,
		withFindings("o/r", 1, "old", day.Add(-48*time.Hour), finding("leak", "x", "old")),
		withFindings("o/r", 2, "edge", day, finding("leak", "x", "edge")),
		withFindings("o/r", 3, "new", day.Add(time.Hour), finding("leak", "x", "new")),
		withFindings("o/s", 4, "s", day, finding("leak", "x", "s1"), finding("leak", "x", "s2"), finding("leak", "x", "s3")),
	)
	cases := []struct {
		name string
		q    RecurrenceQuery
		want string // repo:count/prs
	}{
		{"all, most pull requests first", RecurrenceQuery{Min: 1}, "o/r:3/3 o/s:3/1 "},
		{"repo ignores case", RecurrenceQuery{Repo: "O/R", Min: 1}, "o/r:3/3 "},
		{"window includes its first instant", RecurrenceQuery{Repo: "o/r", Since: day, Min: 1}, "o/r:2/2 "},
		{"minimum is inclusive", RecurrenceQuery{Since: day, Min: 2}, "o/r:2/2 "},
		{"findings of one pull request do not count towards the minimum", RecurrenceQuery{Repo: "o/s", Min: 2}, ""},
		{"nothing reaches the minimum", RecurrenceQuery{Min: 4}, ""},
	}
	for _, c := range cases {
		got, err := l.Recurrences(context.Background(), c.q)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var s string
		for _, r := range got {
			s += fmt.Sprintf("%s:%d/%d ", r.Repo, r.Count, r.PRs)
		}
		if s != c.want {
			t.Errorf("%s: got %q, want %q", c.name, s, c.want)
		}
		if got == nil {
			t.Errorf("%s: nil slice would encode as JSON null", c.name)
		}
	}
}

func TestRecurrencesShowsAtMostThreeDistinctSampleContractsNewestFirst(t *testing.T) {
	l, _ := open(t)
	for i, c := range []string{"one", "two", "three", "four", "four"} {
		record(t, l, withFindings("o/r", i, "s", day.Add(time.Duration(i)*time.Hour), finding("leak", "x", c)))
	}
	got, err := l.Recurrences(context.Background(), RecurrenceQuery{Min: 2})
	if err != nil || len(got) != 1 {
		t.Fatalf("Recurrences() = %+v, %v", got, err)
	}
	if want := []string{"four", "three", "two"}; !reflect.DeepEqual(got[0].Contracts, want) {
		t.Errorf("contracts = %v, want %v", got[0].Contracts, want)
	}
}

func TestRecurrencesOrdersByPullRequestsThenFindings(t *testing.T) {
	l, _ := open(t)
	f := finding("leak", "x", "close")
	// Names run against the wanted order, so sorting by name alone fails.
	record(t, l,
		withFindings("o/a", 1, "s", day, f),
		withFindings("o/b", 1, "s", day, f, f),
		withFindings("o/c", 1, "s", day, f),
		withFindings("o/c", 2, "s", day, f),
		withFindings("o/d", 1, "s", day, f, f, f),
	)
	got, err := l.Recurrences(context.Background(), RecurrenceQuery{Min: 1})
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, r := range got {
		order = append(order, r.Repo)
	}
	if want := []string{"o/c", "o/d", "o/b", "o/a"}; !reflect.DeepEqual(order, want) {
		t.Errorf("order = %v, want %v", order, want)
	}
}

func TestRecurrencesOrdersTiedGroupsByRepoClassAndDirectory(t *testing.T) {
	l, _ := open(t)
	// Every group has one finding in one pull request. "o/B" sorts before
	// "o/a" by bytes, so the repository order must ignore case.
	record(t, l,
		withFindings("o/c", 1, "s", day, finding("a", "a", "c")),
		withFindings("o/B", 1, "s", day, finding("b", "a", "c"), finding("a", "b", "c"), finding("a", "a", "c")),
		withFindings("o/a", 1, "s", day, finding("z", "z", "c")),
	)
	got, err := l.Recurrences(context.Background(), RecurrenceQuery{Min: 1})
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, r := range got {
		order = append(order, r.Repo+" "+r.Class+" "+r.Dir)
	}
	want := []string{"o/a z z", "o/B a a", "o/B a b", "o/B b a", "o/c a a"}
	if !reflect.DeepEqual(order, want) {
		t.Errorf("order = %q, want %q", order, want)
	}
}
