package review

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/engine"
)

// deadlineEngine records how long each attempt was given and what it was told.
// It reports no proof rows, so a non-final attempt is rejected for retry.
type deadlineEngine struct {
	remaining []time.Duration
	prompts   []string
}

func (e *deadlineEngine) Review(ctx context.Context, req engine.Request) ([]byte, error) {
	deadline, _ := ctx.Deadline()
	e.remaining = append(e.remaining, time.Until(deadline))
	e.prompts = append(e.prompts, req.Prompt)
	time.Sleep(300 * time.Millisecond)
	return reportWithProof(""), nil
}

// TestEachAttemptHasTheWholeBudgetItsPromptStates covers the retry on omitted
// proof rows. The poller runs it as a new Review call, so the budget in each
// prompt is true only while each call gets its own full deadline. If attempts
// ever share one, the prompt must state what remains instead.
func TestEachAttemptHasTheWholeBudgetItsPromptStates(t *testing.T) {
	eng := &deadlineEngine{}
	r, _, _ := setup(t, &recordingEngine{})
	r.Engines = func(string) (engine.Engine, error) { return eng, nil }
	r.Timeout = 40 * time.Minute

	if _, err := r.Review(context.Background(), job); err == nil || !strings.Contains(err.Error(), "omitted required proof") {
		t.Fatalf("first attempt error = %v, want a retry for omitted proof rows", err)
	}
	final := job
	final.FinalAttempt = true
	if _, err := r.Review(context.Background(), final); err != nil {
		t.Fatalf("final attempt error = %v", err)
	}

	if len(eng.remaining) != 2 {
		t.Fatalf("engine ran %d times, want once per Review call", len(eng.remaining))
	}
	for i, left := range eng.remaining {
		if left > r.Timeout || left < r.Timeout-200*time.Millisecond {
			t.Errorf("attempt %d was given %s, want the whole %s", i+1, left, r.Timeout)
		}
		if !strings.Contains(eng.prompts[i], "reviewd gives this review 40 minutes") {
			t.Errorf("attempt %d's prompt does not state its 40 minute budget", i+1)
		}
	}
}
