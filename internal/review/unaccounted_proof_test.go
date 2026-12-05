package review

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/poller"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

func reportWithProof(proof string) []byte {
	return reportWithProofAndFindings(proof, "")
}

func reportWithProofAndFindings(proof, findings string) []byte {
	return []byte(`{"verdict":"Reviewed.","proof_tier":"unit","summary":["scope clean"],"proof":[` + proof + `],"not_checked":[],"findings":[` + findings + `]}`)
}

type staticLister struct {
	prs []github.PullRequest
}

func (l staticLister) ListOpenPRs(context.Context, string) ([]github.PullRequest, error) {
	return l.prs, nil
}

func TestOmittedRequiredProofRowReturnsErrorWithoutPostingOrRecording(t *testing.T) {
	eng := &recordingEngine{out: reportWithProof("")}
	r, gh, ws := setup(t, eng)
	var logs bytes.Buffer
	r.Log = slog.New(slog.NewTextHandler(&logs, nil))

	_, err := r.Review(context.Background(), job)
	if err == nil {
		t.Fatal("Review() succeeded when the engine omitted a required proof row; want an error so the poller retries")
	}
	if !strings.Contains(err.Error(), "focused-tests") {
		t.Errorf("error = %v, want the omitted requirement id \"focused-tests\" named", err)
	}
	if len(gh.reviews) != 0 || gh.reactions != 0 {
		t.Errorf("posted %d reviews and %d reactions, want 0", len(gh.reviews), gh.reactions)
	}
	if ws.closed != 1 {
		t.Errorf("checkout closed %d times, want 1", ws.closed)
	}
	out := logs.String()
	for _, want := range []string{"level=WARN", "repo=o/r", "pr=7", "sha=" + head, "focused-tests"} {
		if !strings.Contains(out, want) {
			t.Errorf("warning log missing %q:\n%s", want, out)
		}
	}

	// Multiple omitted requirements are named in required catalog order.
	engMulti := &recordingEngine{out: reportWithProof(satisfiedFocusedTestsProof)}
	rMulti, ghMulti, _ := setup(t, engMulti)
	ghMulti.files = []github.File{{Filename: "internal/queue/claim.go"}}
	_, err = rMulti.Review(context.Background(), job)
	if err == nil {
		t.Fatal("Review() succeeded when multiple required proof rows were omitted")
	}
	if !strings.Contains(err.Error(), "race, contention, flow-diagram") {
		t.Errorf("error = %v, want omitted ids in required order \"race, contention, flow-diagram\"", err)
	}
	if len(ghMulti.reviews) != 0 {
		t.Errorf("posted %d reviews, want 0", len(ghMulti.reviews))
	}
}

func TestPollerDoesNotRecordOmittedProofAndRetriesOnNextCycle(t *testing.T) {
	eng := &recordingEngine{out: reportWithProof("")}
	r, gh, _ := setup(t, eng)
	r.Log = slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))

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
	repos := []targets.Resolved{{FullName: job.Repo, Engine: job.Engine, Model: job.Model}}

	st := p.PollOnce(context.Background(), repos)
	if st.Failed != 1 || st.Reviewed != 0 {
		t.Fatalf("first poll stats = %+v, want Failed=1 Reviewed=0", st)
	}
	if len(gh.reviews) != 0 {
		t.Fatalf("first poll posted %d reviews, want 0", len(gh.reviews))
	}
	recorded, err := store.Reviewed(context.Background(), job.Repo, job.PR.Number, job.PR.HeadSHA)
	if err != nil {
		t.Fatalf("store.Reviewed() error = %v", err)
	}
	if recorded {
		t.Fatal("ledger recorded a head whose engine omitted a required proof row")
	}

	// Next poll: engine now accounts for the required proof row; review posts and records cleanly.
	eng.out = report("")
	st = p.PollOnce(context.Background(), repos)
	if st.Reviewed != 1 || st.Failed != 0 {
		t.Fatalf("retry poll stats = %+v, want Reviewed=1 Failed=0", st)
	}
	if len(gh.reviews) != 1 {
		t.Fatalf("retry poll posted %d reviews, want 1", len(gh.reviews))
	}
	recorded, err = store.Reviewed(context.Background(), job.Repo, job.PR.Number, job.PR.HeadSHA)
	if err != nil {
		t.Fatalf("store.Reviewed() after retry error = %v", err)
	}
	if !recorded {
		t.Fatal("ledger did not record the successful retry")
	}
}

func TestAccountedMissingOrSkippedProofRowPostsBlockingReview(t *testing.T) {
	for _, status := range []string{"missing", "skipped", "bogus", ""} {
		t.Run("status_"+status, func(t *testing.T) {
			proof := `{"requirement":"focused-tests","status":"` + status + `","evidence":"tests did not run in sandbox"}`
			eng := &recordingEngine{out: reportWithProof(proof)}
			r, gh, _ := setup(t, eng)

			res, err := r.Review(context.Background(), job)
			if err != nil {
				t.Fatalf("Review() error = %v, want a posted blocking review when the row is accounted for", err)
			}
			if !res.Blocking || res.MissingProof != 1 {
				t.Errorf("result = %+v, want Blocking=true MissingProof=1", res)
			}
			if len(gh.reviews) != 1 || gh.reactions != 0 {
				t.Fatalf("posted %d reviews and %d reactions, want 1 review and 0 reactions", len(gh.reviews), gh.reactions)
			}
			body := gh.reviews[0].Body
			if !strings.Contains(body, "reviewd:verdict=blocking") || !strings.Contains(body, "missing_proof=1") {
				t.Errorf("review body missing blocking verdict marker:\n%s", body)
			}
		})
	}
}

func TestSatisfiedProofRowWithBlankEvidencePostsBlockingReview(t *testing.T) {
	proof := `{"requirement":"focused-tests","status":"satisfied","evidence":"   "}`
	eng := &recordingEngine{out: reportWithProof(proof)}
	r, gh, _ := setup(t, eng)

	res, err := r.Review(context.Background(), job)
	if err != nil {
		t.Fatalf("Review() error = %v, want a posted blocking review when evidence is blank", err)
	}
	if !res.Blocking || res.MissingProof != 1 {
		t.Errorf("result = %+v, want Blocking=true MissingProof=1", res)
	}
	if len(gh.reviews) != 1 || gh.reactions != 0 {
		t.Fatalf("posted %d reviews and %d reactions, want 1 review and 0 reactions", len(gh.reviews), gh.reactions)
	}
	if body := gh.reviews[0].Body; !strings.Contains(body, "reviewd:verdict=blocking") || !strings.Contains(body, "missing_proof=1") {
		t.Errorf("review body missing blocking verdict marker:\n%s", body)
	}
}

func TestSatisfiedProofRowWithEvidencePostsCleanReview(t *testing.T) {
	eng := &recordingEngine{out: reportWithProof(satisfiedFocusedTestsProof)}
	r, gh, _ := setup(t, eng)

	res, err := r.Review(context.Background(), job)
	if err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	if res.Blocking || res.MissingProof != 0 {
		t.Errorf("result = %+v, want Blocking=false MissingProof=0", res)
	}
	if len(gh.reviews) != 1 || gh.reactions != 1 {
		t.Fatalf("posted %d reviews and %d reactions, want 1 review and 1 thumbs-up", len(gh.reviews), gh.reactions)
	}
	if body := gh.reviews[0].Body; !strings.Contains(body, "reviewd:verdict=clean") || !strings.Contains(body, "missing_proof=0") {
		t.Errorf("review body missing clean verdict marker:\n%s", body)
	}
}

func TestDocOnlyChangeWithEmptyProofPostsCleanReview(t *testing.T) {
	eng := &recordingEngine{out: reportWithProof("")}
	r, gh, _ := setup(t, eng)
	gh.files = []github.File{{Filename: "docs/notes.md"}}
	gh.diff = "diff --git a/docs/notes.md b/docs/notes.md\n--- a/docs/notes.md\n+++ b/docs/notes.md\n@@ -1 +1,2 @@\n # Notes\n+Clarified wording.\n"

	res, err := r.Review(context.Background(), job)
	if err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	if res.Blocking || res.MissingProof != 0 {
		t.Errorf("result = %+v, want Blocking=false MissingProof=0", res)
	}
	if len(gh.reviews) != 1 || gh.reactions != 1 {
		t.Fatalf("posted %d reviews and %d reactions, want 1 review and 1 thumbs-up", len(gh.reviews), gh.reactions)
	}
	if body := gh.reviews[0].Body; !strings.Contains(body, "reviewd:verdict=clean") || !strings.Contains(body, "missing_proof=0") {
		t.Errorf("review body missing clean verdict marker:\n%s", body)
	}
}

func TestBlockingReportWithOmittedProofPostsImmediately(t *testing.T) {
	eng := &recordingEngine{out: reportWithProofAndFindings("", goodFinding)}
	r, gh, _ := setup(t, eng)

	res, err := r.Review(context.Background(), job)
	if err != nil {
		t.Fatalf("Review() error = %v, want immediate blocking post preserving validated findings", err)
	}
	if res.P1 != 1 || !res.Blocking || res.MissingProof != 1 {
		t.Errorf("result = %+v, want P1=1 Blocking=true MissingProof=1", res)
	}
	if len(gh.reviews) != 1 || gh.reactions != 0 {
		t.Fatalf("posted %d reviews and %d reactions, want 1 review and 0 reactions", len(gh.reviews), gh.reactions)
	}
	if len(gh.reviews[0].Comments) != 1 {
		t.Errorf("inline comments = %d, want 1 validated P1 finding preserved", len(gh.reviews[0].Comments))
	}
	body := gh.reviews[0].Body
	for _, want := range []string{"reviewd:verdict=blocking", "missing_proof=1", "focused-tests"} {
		if !strings.Contains(body, want) {
			t.Errorf("review body missing %q:\n%s", want, body)
		}
	}

	// P0, body-only P1 (outside diff), and rejected P1 findings also post immediately.
	p0Finding := strings.Replace(goodFinding, `"severity":"P1"`, `"severity":"P0"`, 1)
	p1BodyOnly := `{"severity":"P1","confidence":"high","class":"false-green-proof","title":"Outside diff",` +
		`"file":"a.go","line":1,"quote":"package a","contract":"must assert","verification":"read a.go","fix":"fix"}`
	p1Rejected := strings.Replace(goodFinding, `"quote":"var added = 2"`, `"quote":"does not exist"`, 1)
	cases := []struct {
		name            string
		finding         string
		wantP0, wantP1  int
		wantRejectedBlk int
	}{
		{"p0", p0Finding, 1, 0, 0},
		{"p1_body_only", p1BodyOnly, 0, 1, 0},
		{"p1_rejected", p1Rejected, 0, 0, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engCase := &recordingEngine{out: reportWithProofAndFindings("", tc.finding)}
			rCase, ghCase, _ := setup(t, engCase)
			resCase, err := rCase.Review(context.Background(), job)
			if err != nil {
				t.Fatalf("Review() error = %v, want immediate blocking post", err)
			}
			if resCase.P0 != tc.wantP0 || resCase.P1 != tc.wantP1 || resCase.RejectedBlocking != tc.wantRejectedBlk || !resCase.Blocking || resCase.MissingProof != 1 {
				t.Errorf("result = %+v, want P0=%d P1=%d RejectedBlocking=%d Blocking=true MissingProof=1",
					resCase, tc.wantP0, tc.wantP1, tc.wantRejectedBlk)
			}
			if len(ghCase.reviews) != 1 || ghCase.reactions != 0 {
				t.Errorf("posted %d reviews and %d reactions, want 1 and 0", len(ghCase.reviews), ghCase.reactions)
			}
		})
	}
}

func TestNonBlockingFindingsWithOmittedProofRetryUntilFinalAttempt(t *testing.T) {
	p2Finding := strings.Replace(goodFinding, `"severity":"P1"`, `"severity":"P2"`, 1)
	p3Finding := strings.Replace(goodFinding, `"severity":"P1"`, `"severity":"P3"`, 1)
	cases := []struct {
		name               string
		findings           string
		wantP2, wantInline int
	}{
		{"p2_only", p2Finding, 1, 1},
		{"p3_only", p3Finding, 0, 0},
		{"p2_and_p3", p2Finding + "," + strings.Replace(p3Finding, `"title":"Asserts nothing"`, `"title":"Nit"`, 1), 1, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng := &recordingEngine{out: reportWithProofAndFindings("", tc.findings)}
			r, gh, _ := setup(t, eng)
			r.Log = slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))

			if _, err := r.Review(context.Background(), job); err == nil {
				t.Fatal("Review() succeeded on non-final attempt with omitted proof and no blocking findings; want retry error")
			} else if !strings.Contains(err.Error(), "focused-tests") {
				t.Errorf("error = %v, want omitted requirement id \"focused-tests\"", err)
			}
			if len(gh.reviews) != 0 || gh.reactions != 0 {
				t.Fatalf("non-final attempt posted %d reviews and %d reactions, want 0", len(gh.reviews), gh.reactions)
			}

			finalJob := job
			finalJob.FinalAttempt = true
			res, err := r.Review(context.Background(), finalJob)
			if err != nil {
				t.Fatalf("Review() on FinalAttempt error = %v, want blocking review naming missing proof", err)
			}
			if !res.Blocking || res.MissingProof != 1 || res.P0 != 0 || res.P1 != 0 || res.P2 != tc.wantP2 {
				t.Errorf("FinalAttempt result = %+v, want Blocking=true MissingProof=1 P0=0 P1=0 P2=%d", res, tc.wantP2)
			}
			if len(gh.reviews) != 1 || gh.reactions != 0 {
				t.Fatalf("FinalAttempt posted %d reviews and %d reactions, want 1 and 0", len(gh.reviews), gh.reactions)
			}
			if len(gh.reviews[0].Comments) != tc.wantInline {
				t.Errorf("FinalAttempt inline comments = %d, want %d", len(gh.reviews[0].Comments), tc.wantInline)
			}
			body := gh.reviews[0].Body
			for _, want := range []string{"reviewd:verdict=blocking", "missing_proof=1", "focused-tests"} {
				if !strings.Contains(body, want) {
					t.Errorf("FinalAttempt review body missing %q:\n%s", want, body)
				}
			}
		})
	}
}

func TestZeroFindingOmittedProofPostsBlockingReviewOnFinalAttempt(t *testing.T) {
	eng := &recordingEngine{out: reportWithProof("")}
	r, gh, _ := setup(t, eng)

	finalJob := job
	finalJob.FinalAttempt = true
	res, err := r.Review(context.Background(), finalJob)
	if err != nil {
		t.Fatalf("Review() on FinalAttempt error = %v, want blocking review naming missing proof", err)
	}
	if !res.Blocking || res.MissingProof != 1 {
		t.Errorf("result = %+v, want Blocking=true MissingProof=1", res)
	}
	if len(gh.reviews) != 1 || gh.reactions != 0 {
		t.Fatalf("posted %d reviews and %d reactions, want 1 review and 0 reactions", len(gh.reviews), gh.reactions)
	}
	body := gh.reviews[0].Body
	for _, want := range []string{"reviewd:verdict=blocking", "missing_proof=1", "focused-tests"} {
		if !strings.Contains(body, want) {
			t.Errorf("review body missing %q:\n%s", want, body)
		}
	}
}

func TestPollerExhaustionPostsBlockingReviewWhenEngineAlwaysOmitsProof(t *testing.T) {
	eng := &recordingEngine{out: reportWithProof("")}
	r, gh, _ := setup(t, eng)
	r.Log = slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))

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
		MaxAttempts: 3,
		Log:         slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	}
	repos := []targets.Resolved{{FullName: job.Repo, Engine: job.Engine, Model: job.Model}}

	// Attempts 1 and 2 retry without posting or recording.
	for attempt := 1; attempt <= 2; attempt++ {
		st := p.PollOnce(context.Background(), repos)
		if st.Failed != 1 || st.Reviewed != 0 {
			t.Fatalf("poll %d stats = %+v, want Failed=1 Reviewed=0", attempt, st)
		}
		if len(gh.reviews) != 0 {
			t.Fatalf("poll %d posted %d reviews, want 0", attempt, len(gh.reviews))
		}
		recorded, err := store.Reviewed(context.Background(), job.Repo, job.PR.Number, job.PR.HeadSHA)
		if err != nil {
			t.Fatalf("poll %d store.Reviewed() error = %v", attempt, err)
		}
		if recorded {
			t.Fatalf("poll %d recorded head before final attempt", attempt)
		}
	}

	// Attempt 3 (FinalAttempt=true) posts a blocking review naming the omitted proof and records the ledger row.
	st := p.PollOnce(context.Background(), repos)
	if st.Failed != 0 || st.Reviewed != 1 {
		t.Fatalf("poll 3 stats = %+v, want Failed=0 Reviewed=1", st)
	}
	if len(gh.reviews) != 1 || gh.reactions != 0 {
		t.Fatalf("poll 3 posted %d reviews and %d reactions, want 1 review and 0 reactions", len(gh.reviews), gh.reactions)
	}
	body := gh.reviews[0].Body
	for _, want := range []string{"reviewd:verdict=blocking", "missing_proof=1", "focused-tests"} {
		if !strings.Contains(body, want) {
			t.Errorf("poll 3 review body missing %q:\n%s", want, body)
		}
	}
	recorded, err := store.Reviewed(context.Background(), job.Repo, job.PR.Number, job.PR.HeadSHA)
	if err != nil {
		t.Fatalf("poll 3 store.Reviewed() error = %v", err)
	}
	if !recorded {
		t.Fatal("poll 3 did not record the posted blocking review in the ledger")
	}

	// Poll 4 skips the already-reviewed head without dispatching again.
	st = p.PollOnce(context.Background(), repos)
	if st.AlreadyReviewed != 1 || st.Dispatched != 0 || st.GivenUp != 0 {
		t.Fatalf("poll 4 stats = %+v, want AlreadyReviewed=1 Dispatched=0 GivenUp=0", st)
	}
	if len(gh.reviews) != 1 {
		t.Fatalf("poll 4 posted %d total reviews, want 1", len(gh.reviews))
	}
}
