package review

import (
	"bytes"
	"context"
	"errors"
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

// repairingEngine implements both engine.Engine and engine.Repairer for tests.
type repairingEngine struct {
	recordingEngine
	repairOut       []byte
	repairErr       error
	repairCalls     int
	repairReqs      []engine.RepairRequest
	repairDeadlines []time.Duration
	repairSleep     time.Duration
}

func (e *repairingEngine) Repair(ctx context.Context, req engine.RepairRequest) ([]byte, error) {
	e.repairCalls++
	e.repairReqs = append(e.repairReqs, req)
	if dl, ok := ctx.Deadline(); ok {
		e.repairDeadlines = append(e.repairDeadlines, time.Until(dl))
	}
	if e.repairSleep > 0 {
		select {
		case <-time.After(e.repairSleep):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return e.repairOut, e.repairErr
}

var _ engine.Repairer = (*repairingEngine)(nil)

func repairSetup(t *testing.T, eng *repairingEngine) (*Reviewer, *fakeGitHub, *fakeWorkspaces, *bytes.Buffer) {
	t.Helper()
	r, gh, ws := setup(t, &eng.recordingEngine)
	r.Engines = func(string) (engine.Engine, error) { return eng, nil }
	var buf bytes.Buffer
	r.Log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return r, gh, ws, &buf
}

func TestSingleTurnRepairFixesJSONParseFailureOnNonFinalAttempt(t *testing.T) {
	eng := &repairingEngine{
		recordingEngine: recordingEngine{
			out: append(report(""), "\nTrailing prose that broke JSON parsing."...),
		},
		repairOut: report(""),
	}
	r, gh, ws, buf := repairSetup(t, eng)

	j := job
	j.ReasoningEffort = "xhigh"
	res, err := r.Review(context.Background(), j)
	if err != nil {
		t.Fatalf("Review() error = %v, want single-turn repair to recover", err)
	}
	if res.Blocking || res.MissingProof != 0 {
		t.Errorf("result = %+v, want Blocking=false MissingProof=0", res)
	}
	if eng.repairCalls != 1 {
		t.Fatalf("Repair calls = %d, want 1", eng.repairCalls)
	}
	if len(gh.reviews) != 1 || gh.reactions != 1 {
		t.Fatalf("posted %d reviews and %d reactions, want 1 and 1", len(gh.reviews), gh.reactions)
	}

	req := eng.repairReqs[0]
	if req.Workspace != ws.lastDir {
		t.Errorf("RepairRequest.Workspace = %q, want %q", req.Workspace, ws.lastDir)
	}
	if req.Model != job.Model {
		t.Errorf("RepairRequest.Model = %q, want %q", req.Model, job.Model)
	}
	if req.Effort != "xhigh" {
		t.Errorf("RepairRequest.Effort = %q, want xhigh", req.Effort)
	}
	if len(req.ProofIDs) != 1 || req.ProofIDs[0] != "focused-tests" {
		t.Errorf("RepairRequest.ProofIDs = %v, want [focused-tests]", req.ProofIDs)
	}
	for _, want := range []string{"unexpected text after the report", "Trailing prose that broke JSON parsing.", "single valid JSON object"} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("repair prompt missing %q:\n%s", want, req.Prompt)
		}
	}
	logOut := buf.String()
	for _, want := range []string{"single-turn repair succeeded", "reason=parse_error", "duration=", "repo=o/r", "pr=7", "sha=" + head} {
		if !strings.Contains(logOut, want) {
			t.Errorf("log missing %q:\n%s", want, logOut)
		}
	}
}

func TestSingleTurnRepairFixesOmittedProofRowsWithoutDuplicatingNotes(t *testing.T) {
	eng := &repairingEngine{
		recordingEngine: recordingEngine{
			out: reportWithProof(satisfiedFocusedTestsProof),
		},
		repairOut: reportWithProof(
			satisfiedFocusedTestsProof + `,` +
				`{"requirement":"race","status":"missing","evidence":"not run in pass"},` +
				`{"requirement":"contention","status":"not_applicable","evidence":"no shared locks"},` +
				`{"requirement":"flow-diagram","status":"missing","evidence":"not provided"}`,
		),
	}
	r, gh, _, buf := repairSetup(t, eng)
	gh.files = []github.File{{Filename: "internal/queue/claim.go"}}
	gh.branch = "trunk" // untrusted base adds a reviewd note; verify it is not duplicated

	res, err := r.Review(context.Background(), job)
	if err != nil {
		t.Fatalf("Review() error = %v, want single-turn proof repair to recover", err)
	}
	if eng.repairCalls != 1 {
		t.Fatalf("Repair calls = %d, want 1", eng.repairCalls)
	}
	if !res.Blocking || res.MissingProof != 2 {
		t.Errorf("result = %+v, want Blocking=true MissingProof=2 (honest missing rows)", res)
	}
	if len(gh.reviews) != 1 {
		t.Fatalf("posted %d reviews, want 1", len(gh.reviews))
	}

	req := eng.repairReqs[0]
	for _, want := range []string{"race", "contention", "flow-diagram", "Never fabricate", `"missing"`, `"not_applicable"`} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("proof repair prompt missing %q:\n%s", want, req.Prompt)
		}
	}
	// reviewd's untrusted-base note must appear exactly once in the posted review body.
	const baseNote = "rules and skills were not loaded"
	if got := strings.Count(gh.reviews[0].Body, baseNote); got != 1 {
		t.Errorf("base-branch note appeared %d times in posted body, want 1:\n%s", got, gh.reviews[0].Body)
	}
	logOut := buf.String()
	for _, want := range []string{"single-turn repair succeeded", "reason=unaccounted_proof", "duration=", "repo=o/r", "pr=7", "sha=" + head} {
		if !strings.Contains(logOut, want) {
			t.Errorf("log missing %q:\n%s", want, logOut)
		}
	}
}

func TestSingleTurnRepairRunsAtMostOnceAndFallsBackToRetry(t *testing.T) {
	cases := []struct {
		name      string
		reviewOut []byte
		repairOut []byte
		repairErr error
		wantErr   string
	}{
		{
			name:      "parse error stays unparsable",
			reviewOut: []byte(`{"verdict":`),
			repairOut: []byte(`still not json`),
			wantErr:   "invalid character",
		},
		{
			name:      "parse error repaired into omitted proof does not repair twice",
			reviewOut: []byte(`{"verdict":`),
			repairOut: reportWithProof(""),
			wantErr:   "focused-tests",
		},
		{
			name:      "omitted proof stays omitted",
			reviewOut: reportWithProof(""),
			repairOut: reportWithProof(""),
			wantErr:   "focused-tests",
		},
		{
			name:      "omitted proof repaired into unparsable output",
			reviewOut: reportWithProof(""),
			repairOut: []byte(`not json`),
			wantErr:   "invalid character",
		},
		{
			name:      "repair subprocess fails on parse error",
			reviewOut: []byte(`{"verdict":`),
			repairErr: errors.New("engine: opencode: exit status 1"),
			wantErr:   "unexpected EOF",
		},
		{
			name:      "repair subprocess fails on omitted proof",
			reviewOut: reportWithProof(""),
			repairErr: errors.New("engine: opencode: exit status 1"),
			wantErr:   "focused-tests",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng := &repairingEngine{
				recordingEngine: recordingEngine{out: tc.reviewOut},
				repairOut:       tc.repairOut,
				repairErr:       tc.repairErr,
			}
			r, gh, _, buf := repairSetup(t, eng)

			_, err := r.Review(context.Background(), job)
			if err == nil {
				t.Fatal("Review() succeeded, want retry error")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %v, want substring %q", err, tc.wantErr)
			}
			if eng.repairCalls != 1 {
				t.Errorf("Repair calls = %d, want exactly 1", eng.repairCalls)
			}
			if len(gh.reviews) != 0 || gh.reactions != 0 {
				t.Errorf("posted %d reviews and %d reactions, want 0", len(gh.reviews), gh.reactions)
			}
			if strings.Contains(buf.String(), "single-turn repair succeeded") {
				t.Errorf("log claimed repair succeeded despite failure:\n%s", buf.String())
			}
		})
	}
}

func TestSingleTurnRepairSkipsFinalAttemptAndBlockingReports(t *testing.T) {
	t.Run("final attempt parse error skips repair", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: []byte(`{"verdict":`)},
			repairOut:       report(""),
		}
		r, gh, _, _ := repairSetup(t, eng)
		finalJob := job
		finalJob.FinalAttempt = true

		if _, err := r.Review(context.Background(), finalJob); err == nil {
			t.Fatal("Review() succeeded on unparsable final attempt")
		}
		if eng.repairCalls != 0 {
			t.Errorf("Repair calls = %d, want 0 on FinalAttempt", eng.repairCalls)
		}
		if len(gh.reviews) != 0 {
			t.Errorf("posted %d reviews, want 0", len(gh.reviews))
		}
	})

	t.Run("final attempt omitted proof posts blocking without repair", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: reportWithProof("")},
			repairOut:       report(""),
		}
		r, gh, _, _ := repairSetup(t, eng)
		finalJob := job
		finalJob.FinalAttempt = true

		res, err := r.Review(context.Background(), finalJob)
		if err != nil {
			t.Fatalf("Review() error = %v", err)
		}
		if !res.Blocking || res.MissingProof != 1 {
			t.Errorf("result = %+v, want Blocking=true MissingProof=1", res)
		}
		if eng.repairCalls != 0 {
			t.Errorf("Repair calls = %d, want 0 on FinalAttempt", eng.repairCalls)
		}
		if len(gh.reviews) != 1 {
			t.Errorf("posted %d reviews, want 1", len(gh.reviews))
		}
	})

	t.Run("blocking finding with omitted proof posts immediately without repair", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: reportWithProofAndFindings("", goodFinding)},
			repairOut:       report(goodFinding),
		}
		r, gh, _, _ := repairSetup(t, eng)

		res, err := r.Review(context.Background(), job)
		if err != nil {
			t.Fatalf("Review() error = %v", err)
		}
		if res.P1 != 1 || !res.Blocking || res.MissingProof != 1 {
			t.Errorf("result = %+v, want P1=1 Blocking=true MissingProof=1", res)
		}
		if eng.repairCalls != 0 {
			t.Errorf("Repair calls = %d, want 0 when blocking findings are present", eng.repairCalls)
		}
		if len(gh.reviews) != 1 {
			t.Errorf("posted %d reviews, want 1", len(gh.reviews))
		}
	})
}

func TestSingleTurnRepairRespectsTimeoutBudget(t *testing.T) {
	t.Run("insufficient remaining budget skips repair", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: reportWithProof("")},
			repairOut:       report(""),
		}
		r, gh, _, _ := repairSetup(t, eng)
		r.Timeout = 2 * time.Second // below repairMinBudget (5s)

		if _, err := r.Review(context.Background(), job); err == nil {
			t.Fatal("Review() succeeded despite omitted proof and insufficient repair budget")
		}
		if eng.repairCalls != 0 {
			t.Errorf("Repair calls = %d, want 0 when remaining budget < repairMinBudget", eng.repairCalls)
		}
		if len(gh.reviews) != 0 {
			t.Errorf("posted %d reviews, want 0", len(gh.reviews))
		}
	})

	t.Run("large review timeout caps repair to repairMaxTimeout", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: reportWithProof("")},
			repairOut:       report(""),
		}
		r, _, _, _ := repairSetup(t, eng)
		r.Timeout = 30 * time.Minute

		if _, err := r.Review(context.Background(), job); err != nil {
			t.Fatalf("Review() error = %v", err)
		}
		if len(eng.repairDeadlines) != 1 {
			t.Fatalf("recorded %d repair deadlines, want 1", len(eng.repairDeadlines))
		}
		got := eng.repairDeadlines[0]
		if got > repairMaxTimeout || got < repairMaxTimeout-5*time.Second {
			t.Errorf("repair deadline = %v, want capped near %v", got, repairMaxTimeout)
		}
	})

	t.Run("moderate review timeout bounds repair to remaining budget", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: reportWithProof("")},
			repairOut:       report(""),
		}
		r, _, _, _ := repairSetup(t, eng)
		r.Timeout = 30 * time.Second

		if _, err := r.Review(context.Background(), job); err != nil {
			t.Fatalf("Review() error = %v", err)
		}
		if len(eng.repairDeadlines) != 1 {
			t.Fatalf("recorded %d repair deadlines, want 1", len(eng.repairDeadlines))
		}
		got := eng.repairDeadlines[0]
		if got > 30*time.Second || got < 25*time.Second {
			t.Errorf("repair deadline = %v, want bounded near 30s", got)
		}
	})
}

func TestPollerRecordsRepairedReviewAndNeverRecordsFailedRepair(t *testing.T) {
	t.Run("failed repair is never recorded and retries on next poll", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: reportWithProof("")},
			repairOut:       reportWithProof(""),
		}
		r, gh, _, _ := repairSetup(t, eng)
		store, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"))
		if err != nil {
			t.Fatalf("ledger.Open() error = %v", err)
		}
		defer store.Close()

		p := &poller.Poller{
			Lister:     staticLister{prs: []github.PullRequest{job.PR}},
			Store:      store,
			Reviewer:   r,
			BypassGate: true,
			Log:        slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
		}
		repos := []targets.Resolved{{FullName: job.Repo, Engine: "opencode", Model: job.Model}}

		st := p.PollOnce(context.Background(), repos)
		if st.Failed != 1 || st.Reviewed != 0 || len(gh.reviews) != 0 {
			t.Fatalf("poll 1 stats = %+v, reviews=%d; want Failed=1 Reviewed=0 reviews=0", st, len(gh.reviews))
		}
		if recorded, err := store.Reviewed(context.Background(), job.Repo, job.PR.Number, job.PR.HeadSHA); err != nil || recorded {
			t.Fatalf("after failed repair: store.Reviewed() = %v, %v; want false, nil", recorded, err)
		}

		// Second poll: repair now succeeds; review posts and records in ledger.
		eng.repairOut = report("")
		st = p.PollOnce(context.Background(), repos)
		if st.Reviewed != 1 || st.Failed != 0 || len(gh.reviews) != 1 {
			t.Fatalf("poll 2 stats = %+v, reviews=%d; want Reviewed=1 Failed=0 reviews=1", st, len(gh.reviews))
		}
		if recorded, err := store.Reviewed(context.Background(), job.Repo, job.PR.Number, job.PR.HeadSHA); err != nil || !recorded {
			t.Fatalf("after successful repair: store.Reviewed() = %v, %v; want true, nil", recorded, err)
		}
	})
}
