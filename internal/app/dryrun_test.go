package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/ledger"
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
	for _, want := range []string{"DRY RUN", "o/r#7", "echo engine: no review was performed", "thumbs-up"} {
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

func TestOnlyPRLimitsWhichPullRequestsAreConsidered(t *testing.T) {
	e := newEnv(t)
	e.opts.OnlyPR = 99 // the fake has only #7
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Once(context.Background())
	a.Close()
	if st.PRsSeen != 0 || st.Reviewed != 0 {
		t.Errorf("stats = %+v, want #7 ignored when only #99 is wanted", st)
	}

	e = newEnv(t)
	e.opts.OnlyPR = 7
	a, err = New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if st, _ := a.Once(context.Background()); st.Reviewed != 1 {
		t.Errorf("stats = %+v, want #7 reviewed", st)
	}
}
