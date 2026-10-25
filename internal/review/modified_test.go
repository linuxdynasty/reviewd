package review

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestReviewWarnsNamingThePathsTheEngineChangedAndStillPosts(t *testing.T) {
	var logs bytes.Buffer
	eng := &recordingEngine{out: report(goodFinding)}
	r, gh, ws := setup(t, eng)
	r.Log = slog.New(slog.NewTextHandler(&logs, nil))
	ws.modified = []string{"go.sum", "gen/zz_generated.go"}

	res, err := r.Review(context.Background(), job)
	if err != nil {
		t.Fatalf("Review() error = %v; a rewritten checkout must not fail the review", err)
	}
	if res.P1 != 1 || len(gh.reviews) != 1 {
		t.Errorf("result = %+v, posted %d reviews; want the finding posted as usual", res, len(gh.reviews))
	}
	out := logs.String()
	for _, want := range []string{"level=WARN", "go.sum", "gen/zz_generated.go", "changed the checkout"} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q does not contain %q", out, want)
		}
	}
}

func TestReviewSaysNothingAboutAnUntouchedCheckout(t *testing.T) {
	var logs bytes.Buffer
	r, _, _ := setup(t, &recordingEngine{out: report(goodFinding)})
	r.Log = slog.New(slog.NewTextHandler(&logs, nil))

	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), "changed the checkout") || strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("log %q has a warning for an untouched checkout", logs.String())
	}
}

func TestReviewStillPostsWhenTheChangeCheckItselfFails(t *testing.T) {
	var logs bytes.Buffer
	r, gh, ws := setup(t, &recordingEngine{out: report(goodFinding)})
	r.Log = slog.New(slog.NewTextHandler(&logs, nil))
	ws.modifiedErr = errors.New("git status failed")

	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	if len(gh.reviews) != 1 {
		t.Errorf("posted %d reviews, want 1", len(gh.reviews))
	}
	if !strings.Contains(logs.String(), "git status failed") {
		t.Errorf("log %q does not report the failed check", logs.String())
	}
}

func TestReviewCapsTheChangedPathsItLogs(t *testing.T) {
	var logs bytes.Buffer
	r, _, ws := setup(t, &recordingEngine{out: report("")})
	r.Log = slog.New(slog.NewTextHandler(&logs, nil))
	for i := 0; i < maxLoggedPaths+5; i++ {
		ws.modified = append(ws.modified, "f"+strings.Repeat("x", i)+".txt")
	}

	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), fmt.Sprintf("changed=%d", maxLoggedPaths+5)) || strings.Contains(logs.String(), ws.modified[maxLoggedPaths+4]) {
		t.Errorf("log %q should report the full count but name only %d paths", logs.String(), maxLoggedPaths)
	}
}
