package review

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func reportWith(verdict, findings string) string {
	return `{"verdict":"` + verdict + `","proof_tier":"unit","summary":[],"proof":[` + satisfiedFocusedTestsProof + `],"not_checked":[],"findings":[` + findings + `]}`
}

func TestARevisedReportAfterTheFirstIsThePostedOneAndTheLogSaysSo(t *testing.T) {
	// The model answered, a background check finished, and it sent a revised
	// report. Rejecting the pair threw away a review that took fifteen minutes.
	out := reportWith("First verdict.", goodFinding) + "\n" + reportWith("Revised verdict.", "")
	r, gh, _ := setup(t, &recordingEngine{out: []byte(out)})
	var buf bytes.Buffer
	r.Log = slog.New(slog.NewTextHandler(&buf, nil))

	res, err := r.Review(context.Background(), job)
	if err != nil {
		t.Fatalf("Review() error = %v, want the last report used", err)
	}
	if len(gh.reviews) != 1 {
		t.Fatalf("posted %d reviews, want 1", len(gh.reviews))
	}
	body := gh.reviews[0].Body
	if !strings.Contains(body, "Revised verdict.") || strings.Contains(body, "First verdict.") {
		t.Errorf("the posted review is not the last report:\n%s", body)
	}
	if res.P1 != 0 || len(gh.reviews[0].Comments) != 0 {
		t.Errorf("result = %+v: a finding of the superseded first report was posted", res)
	}
	if !strings.Contains(buf.String(), "several reports") || !strings.Contains(buf.String(), "reports=2") {
		t.Errorf("the log does not say the engine sent several reports:\n%s", buf.String())
	}
}

func TestOneReportIsLoggedAsOne(t *testing.T) {
	r, _, _ := setup(t, &recordingEngine{out: report("")})
	var buf bytes.Buffer
	r.Log = slog.New(slog.NewTextHandler(&buf, nil))
	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "several reports") {
		t.Errorf("a single report was logged as several:\n%s", buf.String())
	}
}
