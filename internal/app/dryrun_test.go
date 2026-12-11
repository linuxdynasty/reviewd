package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/lock"
)

func TestDryRunPrintsTheReviewAndChangesNothing(t *testing.T) {
	e := newEnv(t)
	var out strings.Builder
	e.opts.DryRun = &out
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	st, err := a.Once(context.Background())
	if err != nil || st.Reviewed != 1 {
		t.Fatalf("Once() = %+v, %v, want the review to run", st, err)
	}
	if reviews, reactions := e.gh.snapshot(); len(reviews) != 0 || reactions != 0 {
		t.Errorf("dry run posted %d reviews and %d reactions to GitHub", len(reviews), reactions)
	}
	for _, want := range []string{"DRY RUN", "o/r#7", "echo engine: no review was performed", "Required proof not shown"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry run output missing %q:\n%s", want, out.String())
		}
	}

	// Nothing was recorded, so a real run afterwards still reviews the head.
	if sum := ledgerTotal(t, e.state); sum != 0 {
		t.Errorf("ledger holds %d reviews after a dry run, want 0", sum)
	}
	st, _ = a.Once(context.Background())
	if st.Reviewed != 1 || st.AlreadyReviewed != 0 {
		t.Errorf("second dry run = %+v, want the head reviewed again because nothing is recorded", st)
	}
}

func ledgerTotal(t *testing.T, state string) int {
	t.Helper()
	led, err := ledger.Open(filepath.Join(state, "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()
	sum, err := led.Summary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return sum.Total
}

func TestOnlyPRNamingAPullRequestThatDoesNotExistIsAnError(t *testing.T) {
	e := newEnv(t)
	e.opts.OnlyPR = 99 // the fake has only #7
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Once(context.Background())
	a.Close()
	if st.RepoErrors != 1 || st.Reviewed != 0 {
		t.Errorf("stats = %+v, want a repo error for the missing #99, not a silent no-op", st)
	}
}

func TestOnlyPRReviewsThatPullRequest(t *testing.T) {
	e := newEnv(t)
	e.opts.OnlyPR = 7
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if st, _ := a.Once(context.Background()); st.Reviewed != 1 {
		t.Errorf("stats = %+v, want #7 reviewed", st)
	}
}

func TestAMergedPullRequestCanBeDryRunButNeverReallyReviewed(t *testing.T) {
	// Dry run: allowed, so the reviewer can be tried on changes known to be good.
	e := newEnv(t)
	e.gh.closed = true
	var out strings.Builder
	e.opts.OnlyPR, e.opts.DryRun = 7, &out
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Once(context.Background())
	a.Close()
	if st.Reviewed != 1 || !strings.Contains(out.String(), "DRY RUN") {
		t.Errorf("stats = %+v, output = %q, want the merged PR reviewed as a dry run", st, out.String())
	}
	if reviews, _ := e.gh.snapshot(); len(reviews) != 0 {
		t.Error("a dry run posted to GitHub")
	}

	// Real run: refused. Reviews on closed pull requests are noise, and this
	// path exists only for judging the reviewer.
	e = newEnv(t)
	e.gh.closed = true
	e.opts.OnlyPR = 7
	a, err = New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	st, _ = a.Once(context.Background())
	if st.Reviewed != 0 || st.RepoErrors != 1 {
		t.Errorf("stats = %+v, want the closed PR refused without --dry-run", st)
	}
	if reviews, _ := e.gh.snapshot(); len(reviews) != 0 {
		t.Error("a review was posted to a closed pull request")
	}
}

func TestOnceRefusesToRunBesideADaemonButDryRunMay(t *testing.T) {
	e := newEnv(t)
	cfg := testConfig(t, e.state, "")
	held, err := lock.Acquire(filepath.Join(e.state, "reviewd.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()

	a, err := New(context.Background(), cfg, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Once(context.Background()); !errors.Is(err, lock.ErrLocked) {
		t.Errorf("Once() beside a daemon: error = %v, want ErrLocked (both would post)", err)
	}
	if reviews, _ := e.gh.snapshot(); len(reviews) != 0 {
		t.Errorf("posted %d reviews despite the lock", len(reviews))
	}

	var out strings.Builder
	e.opts.DryRun = &out
	d, err := New(context.Background(), cfg, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if st, err := d.Once(context.Background()); err != nil || st.Reviewed != 1 {
		t.Errorf("dry-run Once() = %+v, %v, want it allowed: it writes nothing", st, err)
	}
}

func TestADryRunKeepsItsGitCacheApartFromTheDaemons(t *testing.T) {
	// A dry run beside a running daemon must not share git lock files with it.
	e := newEnv(t)
	var out strings.Builder
	e.opts.DryRun = &out
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if st, err := a.Once(context.Background()); err != nil || st.Reviewed != 1 {
		t.Fatalf("Once() = %+v, %v", st, err)
	}
	if _, err := os.Stat(filepath.Join(e.state, "repos")); err == nil {
		t.Error("a dry run wrote into the daemon's repository cache")
	}
	if _, err := os.Stat(filepath.Join(e.state, "dry-run", "repos")); err != nil {
		t.Errorf("a dry run did not use its own cache: %v", err)
	}
}
