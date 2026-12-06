package review

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/poller"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

func TestSingleTurnRepairPropagatesTransientError(t *testing.T) {
	const retryAfter = 45 * time.Second

	for _, tc := range []struct {
		name      string
		reviewOut []byte
	}{
		{name: "parse_error", reviewOut: []byte(`{"verdict":`)},
		{name: "unaccounted_proof", reviewOut: reportWithProof("")},
	} {
		t.Run(tc.name+" propagates RetryAfter", func(t *testing.T) {
			eng := &repairingEngine{
				recordingEngine: recordingEngine{out: tc.reviewOut},
				repairErr:       &engine.TransientError{RetryAfter: retryAfter, Msg: "HTTP 429 rate limit exceeded"},
			}
			r, gh, _, _ := repairSetup(t, eng)

			_, err := r.Review(context.Background(), job)
			if err == nil {
				t.Fatal("Review() succeeded despite transient repair error")
			}
			after, ok := engine.IsTransient(err)
			if !ok || after != retryAfter {
				t.Fatalf("engine.IsTransient(%v) = %v, %v; want %v, true", err, after, ok, retryAfter)
			}
			if eng.repairCalls != 1 {
				t.Errorf("Repair calls = %d, want 1", eng.repairCalls)
			}
			if len(gh.reviews) != 0 {
				t.Errorf("posted %d reviews, want 0", len(gh.reviews))
			}
		})

		t.Run(tc.name+" scrubs secret while preserving TransientError", func(t *testing.T) {
			eng := &repairingEngine{
				recordingEngine: recordingEngine{out: tc.reviewOut},
				repairErr:       &engine.TransientError{RetryAfter: retryAfter, Msg: "rate limit exceeded with " + logToken},
			}
			r, _, _, buf := repairSetup(t, eng)
			r.Secrets = []string{logToken}

			_, err := r.Review(context.Background(), job)
			if err == nil {
				t.Fatal("Review() succeeded despite transient repair error")
			}
			after, ok := engine.IsTransient(err)
			if !ok || after != retryAfter {
				t.Fatalf("engine.IsTransient(%v) = %v, %v; want %v, true", err, after, ok, retryAfter)
			}
			assertNoToken(t, "the log", buf.String())
			assertNoToken(t, "the returned error", err.Error())
		})
	}

	t.Run("poller honors RetryAfter backoff without burning MaxAttempts", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: reportWithProof("")},
			repairErr:       &engine.TransientError{RetryAfter: retryAfter, Msg: "HTTP 429 rate limit exceeded"},
		}
		r, gh, _, _ := repairSetup(t, eng)
		store, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"))
		if err != nil {
			t.Fatalf("ledger.Open() error = %v", err)
		}
		defer store.Close()

		p := &poller.Poller{
			Lister:      staticLister{prs: []github.PullRequest{job.PR}},
			Store:       store,
			Reviewer:    r,
			BypassGate:  true,
			MaxAttempts: 2,
			Log:         slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
		}
		repos := []targets.Resolved{{FullName: job.Repo, Engine: "opencode", Model: job.Model}}

		// Run more transient failures than MaxAttempts to confirm attempts are not burned.
		for i := 1; i <= 3; i++ {
			st := p.PollOnce(context.Background(), repos)
			if st.Failed != 1 || st.Reviewed != 0 {
				t.Fatalf("poll %d stats = %+v; want Failed=1 Reviewed=0", i, st)
			}
			if st.Backoff != retryAfter {
				t.Fatalf("poll %d Backoff = %v, want %v", i, st.Backoff, retryAfter)
			}
			if eng.repairCalls != i {
				t.Fatalf("poll %d repairCalls = %d, want %d", i, eng.repairCalls, i)
			}
		}

		// Recovery on poll 4 proves the head was never abandoned.
		eng.repairErr = nil
		eng.repairOut = report("")
		st := p.PollOnce(context.Background(), repos)
		if st.Reviewed != 1 || st.Failed != 0 || len(gh.reviews) != 1 {
			t.Fatalf("recovery poll stats = %+v, reviews=%d; want Reviewed=1 Failed=0 reviews=1", st, len(gh.reviews))
		}
	})
}

func TestSingleTurnRepairSkipsEmptyOrWhitespacePriorOutput(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
	}{
		{name: "nil", raw: nil},
		{name: "empty", raw: []byte("")},
		{name: "whitespace", raw: []byte("   \n\t  ")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng := &repairingEngine{
				recordingEngine: recordingEngine{out: tc.raw},
				repairOut:       report(""),
			}
			r, gh, _, buf := repairSetup(t, eng)

			if _, err := r.Review(context.Background(), job); err == nil {
				t.Fatal("Review() succeeded on empty output, want error")
			}
			if eng.repairCalls != 0 {
				t.Errorf("Repair calls = %d, want 0 for empty/whitespace prior output", eng.repairCalls)
			}
			if len(gh.reviews) != 0 {
				t.Errorf("posted %d reviews, want 0", len(gh.reviews))
			}
			if !strings.Contains(buf.String(), "engine output unusable") {
				t.Errorf("log missing unusable-output entry:\n%s", buf.String())
			}
		})
	}
}

func TestSingleTurnRepairSkipsOversizedInputAndUsesFinalReport(t *testing.T) {
	t.Run("oversized raw on parse_error skips repair", func(t *testing.T) {
		raw := []byte("{" + strings.Repeat("a", maxRepairInputBytes))
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: raw},
			repairOut:       report(""),
		}
		r, gh, _, buf := repairSetup(t, eng)

		if _, err := r.Review(context.Background(), job); err == nil {
			t.Fatal("Review() succeeded on oversized unparsable output")
		}
		if eng.repairCalls != 0 {
			t.Errorf("Repair calls = %d, want 0 when raw exceeds maxRepairInputBytes", eng.repairCalls)
		}
		if len(gh.reviews) != 0 {
			t.Errorf("posted %d reviews, want 0", len(gh.reviews))
		}
		if !strings.Contains(buf.String(), "prior engine output exceeds repair input limit; falling back to full retry") {
			t.Errorf("log missing oversize warning:\n%s", buf.String())
		}
	})

	t.Run("multi-report raw on unaccounted_proof sends only final report without reviewd notes", func(t *testing.T) {
		draft := `{"verdict":"DRAFT_OBSOLETE_VERDICT","proof_tier":"unit","summary":["DRAFT_OBSOLETE_SUMMARY"],"proof":[],"not_checked":["draft-only-note"],"findings":[]}`
		final := `{"verdict":"FINAL_SELECTED_VERDICT","proof_tier":"unit","summary":["FINAL_SELECTED_SUMMARY"],"proof":[],"not_checked":["engine-own-note"],"findings":[]}`
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: []byte(draft + "\n" + final)},
			repairOut:       report(""),
		}
		r, gh, _, _ := repairSetup(t, eng)
		gh.branch = "trunk" // untrusted base adds a reviewd note before proof check

		if _, err := r.Review(context.Background(), job); err != nil {
			t.Fatalf("Review() error = %v", err)
		}
		if eng.repairCalls != 1 {
			t.Fatalf("Repair calls = %d, want 1", eng.repairCalls)
		}
		prompt := eng.repairReqs[0].Prompt
		for _, want := range []string{"FINAL_SELECTED_VERDICT", "FINAL_SELECTED_SUMMARY", "engine-own-note"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("proof repair prompt missing final report field %q:\n%s", want, prompt)
			}
		}
		for _, unwanted := range []string{"DRAFT_OBSOLETE_VERDICT", "DRAFT_OBSOLETE_SUMMARY", "draft-only-note", "rules and skills were not loaded"} {
			if strings.Contains(prompt, unwanted) {
				t.Errorf("proof repair prompt unexpectedly contained %q:\n%s", unwanted, prompt)
			}
		}
		const baseNote = "rules and skills were not loaded"
		if got := strings.Count(gh.reviews[0].Body, baseNote); got != 1 {
			t.Errorf("base-branch note appeared %d times in posted body, want 1", got)
		}
	})

	t.Run("oversized final report on unaccounted_proof skips repair", func(t *testing.T) {
		bigReport, err := json.Marshal(map[string]any{
			"verdict":     "Reviewed.",
			"proof_tier":  "unit",
			"summary":     []string{strings.Repeat("x", maxRepairInputBytes+100)},
			"proof":       []any{},
			"not_checked": []string{},
			"findings":    []any{},
		})
		if err != nil {
			t.Fatal(err)
		}
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: bigReport},
			repairOut:       report(""),
		}
		r, gh, _, buf := repairSetup(t, eng)

		_, err = r.Review(context.Background(), job)
		if err == nil || !strings.Contains(err.Error(), "focused-tests") {
			t.Fatalf("Review() error = %v, want omitted-proof retry error", err)
		}
		if eng.repairCalls != 0 {
			t.Errorf("Repair calls = %d, want 0 when marshaled report exceeds maxRepairInputBytes", eng.repairCalls)
		}
		if len(gh.reviews) != 0 {
			t.Errorf("posted %d reviews, want 0", len(gh.reviews))
		}
		if !strings.Contains(buf.String(), "prior engine output exceeds repair input limit; falling back to full retry") {
			t.Errorf("log missing oversize warning:\n%s", buf.String())
		}
	})
}

type sequencedModifiedWorkspaces struct {
	inner     Checkouts
	responses [][]string
	calls     int
}

func (w *sequencedModifiedWorkspaces) Checkout(ctx context.Context, repo string, pr int, sha string) (Checkout, error) {
	co, err := w.inner.Checkout(ctx, repo, pr, sha)
	if err != nil {
		return nil, err
	}
	return &sequencedModifiedCheckout{Checkout: co, owner: w}, nil
}

type sequencedModifiedCheckout struct {
	Checkout
	owner *sequencedModifiedWorkspaces
}

func (c *sequencedModifiedCheckout) Modified(context.Context) ([]string, error) {
	idx := c.owner.calls
	c.owner.calls++
	if idx < len(c.owner.responses) {
		return c.owner.responses[idx], nil
	}
	return nil, nil
}

func TestSingleTurnRepairWarnsIfRepairModifiedCheckout(t *testing.T) {
	eng := &repairingEngine{
		recordingEngine: recordingEngine{out: reportWithProof("")},
		repairOut:       report(""),
	}
	r, gh, ws, buf := repairSetup(t, eng)
	seqWS := &sequencedModifiedWorkspaces{
		inner:     ws,
		responses: [][]string{nil, {"mutated-by-repair.go"}},
	}
	r.Workspaces = seqWS

	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	if len(gh.reviews) != 1 {
		t.Fatalf("posted %d reviews, want 1", len(gh.reviews))
	}
	if seqWS.calls != 2 {
		t.Fatalf("Checkout.Modified calls = %d, want 2 (after review and after repair)", seqWS.calls)
	}
	logOut := buf.String()
	for _, want := range []string{"changed the checkout", "mutated-by-repair.go"} {
		if !strings.Contains(logOut, want) {
			t.Errorf("log missing %q:\n%s", want, logOut)
		}
	}
}
