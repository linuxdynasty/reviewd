package review

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
)

func TestReviewRunsThePipelineAndPostsTheValidatedFinding(t *testing.T) {
	eng := &recordingEngine{out: report(goodFinding)}
	r, gh, ws := setup(t, eng)

	res, err := r.Review(context.Background(), job)
	if err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	if res.ReviewID != "4242" || res.P1 != 1 || res.P0 != 0 {
		t.Errorf("result = %+v, want review 4242 with one P1", res)
	}
	if len(gh.reviews) != 1 || len(gh.reviews[0].Comments) != 1 || gh.reviews[0].CommitSHA != head {
		t.Fatalf("posted = %+v, want one review with one inline comment on the reviewed head", gh.reviews)
	}
	if gh.reactions != 0 {
		t.Error("thumbs-up added despite a P1")
	}
	if !eng.sawPacket {
		t.Error("the packet did not exist when the engine ran")
	}
	if eng.req.Model != "m1" || !strings.HasSuffix(eng.req.Workspace, "") || eng.req.Workspace == "" {
		t.Errorf("engine request = %+v, want the job's model and the workspace", eng.req)
	}
	for _, want := range []string{"pull request 7 in o/r", "Maintainer rule: use rg."} {
		if !strings.Contains(eng.req.Prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	if ws.closed != 1 {
		t.Errorf("checkout closed %d times, want 1", ws.closed)
	}
	if want := "b" + strings.Repeat("0", 39); ws.baseAsked != want {
		t.Errorf("rules read from %q, want the base commit %q: the head is the pull request's own code", ws.baseAsked, want)
	}
}

func TestRepushFlagReachesThePrompt(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, _, _ := setup(t, eng)
	j := job
	j.Repush = true
	j.ReasoningEffort = "xhigh"
	if _, err := r.Review(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(eng.req.Prompt, "This is a re-push") {
		t.Error("re-push clause missing from the prompt")
	}
	if eng.req.Effort != "xhigh" {
		t.Errorf("engine request Effort = %q, want xhigh", eng.req.Effort)
	}
}

func TestFabricatedFindingIsDroppedAndNeverCounted(t *testing.T) {
	fake := strings.Replace(goodFinding, "var added = 2", "this line does not exist", 1)
	eng := &recordingEngine{out: report(fake)}
	r, gh, _ := setup(t, eng)

	res, err := r.Review(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	if res.P1 != 0 || len(gh.reviews[0].Comments) != 0 {
		t.Errorf("result = %+v, comments = %d: a finding with a fabricated quote was posted", res, len(gh.reviews[0].Comments))
	}
	if !strings.Contains(gh.reviews[0].Body, "dropped") {
		t.Errorf("body does not mention the dropped finding:\n%s", gh.reviews[0].Body)
	}
	if gh.reactions != 0 {
		t.Error("thumbs-up added although a P1 claim was dropped: that is not an all-clear")
	}
}

func TestFailuresPostNothingAndStillCloseTheCheckout(t *testing.T) {
	cases := map[string]func(*recordingEngine, *fakeGitHub, *fakeWorkspaces){
		"engine fails":     func(e *recordingEngine, _ *fakeGitHub, _ *fakeWorkspaces) { e.err = errors.New("muse exited 1") },
		"engine says text": func(e *recordingEngine, _ *fakeGitHub, _ *fakeWorkspaces) { e.out = []byte("Looks good to me!") },
		"unknown field": func(e *recordingEngine, _ *fakeGitHub, _ *fakeWorkspaces) {
			e.out = []byte(`{"verdict":"ok","approve":true}`)
		},
		"head moved": func(_ *recordingEngine, g *fakeGitHub, _ *fakeWorkspaces) { g.headSHA = "bbbb" },
		"diff rate limited": func(_ *recordingEngine, g *fakeGitHub, _ *fakeWorkspaces) {
			g.diffErr = &github.RateLimitError{RetryAfter: time.Second}
		},
		"post fails": func(_ *recordingEngine, g *fakeGitHub, _ *fakeWorkspaces) { g.createErr = errors.New("500") },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			eng := &recordingEngine{out: report("")}
			r, gh, ws := setup(t, eng)
			mutate(eng, gh, ws)
			if _, err := r.Review(context.Background(), job); err == nil {
				t.Fatal("Review() succeeded, want an error so the ledger does not record it")
			}
			if len(gh.reviews) != 0 || gh.reactions != 0 {
				t.Errorf("posted %d reviews and %d reactions despite the failure", len(gh.reviews), gh.reactions)
			}
			if ws.closed != 1 {
				t.Errorf("checkout closed %d times, want 1", ws.closed)
			}
		})
	}
}

func TestRateLimitFromGitHubReachesThePoller(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, gh, _ := setup(t, eng)
	gh.diffErr = &github.RateLimitError{RetryAfter: 30 * time.Second}
	_, err := r.Review(context.Background(), job)
	var rl *github.RateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("error = %v, want the rate limit preserved so the poller backs off", err)
	}
}

func TestUnknownEngineAndCheckoutFailuresAreErrors(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, _, _ := setup(t, eng)
	j := job
	j.Engine = "nope"
	if _, err := r.Review(context.Background(), j); err == nil {
		t.Error("unknown engine accepted")
	}
	r, _, ws := setup(t, eng)
	ws.err = errors.New("git fetch failed")
	if _, err := r.Review(context.Background(), job); err == nil {
		t.Error("checkout failure swallowed")
	}
}

func TestEngineIsStoppedAtTheTimeout(t *testing.T) {
	eng := &recordingEngine{out: report(""), sleep: 10 * time.Second}
	r, gh, ws := setup(t, eng)
	r.Timeout = 50 * time.Millisecond
	start := time.Now()
	if _, err := r.Review(context.Background(), job); err == nil {
		t.Fatal("Review() succeeded after the engine timed out")
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("took %v, want the per-review timeout enforced", time.Since(start))
	}
	if len(gh.reviews) != 0 || ws.closed != 1 {
		t.Errorf("posted %d, closed %d", len(gh.reviews), ws.closed)
	}
}

func TestRunChecksReachesThePrompt(t *testing.T) {
	for _, on := range []bool{false, true} {
		eng := &recordingEngine{out: report("")}
		r, _, _ := setup(t, eng)
		r.RunChecks = on
		if _, err := r.Review(context.Background(), job); err != nil {
			t.Fatal(err)
		}
		hasRun := strings.Contains(eng.req.Prompt, "GOCACHE=$D")
		if hasRun != on {
			t.Errorf("RunChecks=%v but the prompt invites running code = %v", on, hasRun)
		}
	}
}

func TestAForkNeverGetsItsCodeRunEvenWhenRunChecksIsOn(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, gh, _ := setup(t, eng)
	r.RunChecks = true
	gh.fork = true
	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(eng.req.Prompt, "GOCACHE=$D") {
		t.Error("the engine was invited to run a fork's code: anyone can open one")
	}
	if !strings.Contains(eng.req.Prompt, "does not execute code from the change") {
		t.Error("the fork's review was not given the read-only instructions")
	}
	if body := gh.reviews[0].Body; !strings.Contains(body, "NOT_CHECKED") || !strings.Contains(body, "fork") {
		t.Errorf("the review does not say why the code was not run:\n%s", body)
	}

	// With run_checks off nothing was going to run, so there is no fork note.
	off := &recordingEngine{out: report("")}
	r2, gh2, _ := setup(t, off)
	gh2.fork = true
	if _, err := r2.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gh2.reviews[0].Body, "fork") {
		t.Errorf("a review with run_checks off mentions a fork:\n%s", gh2.reviews[0].Body)
	}

	// A branch in the repository itself is run.
	eng = &recordingEngine{out: report("")}
	r, _, _ = setup(t, eng)
	r.RunChecks = true
	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(eng.req.Prompt, "GOCACHE=$D") {
		t.Error("a same-repository branch was not given the run-checks instructions")
	}
}

func TestTruncatedDiffIsDeclaredNotChecked(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, gh, _ := setup(t, eng)
	gh.diff = strings.Repeat("+x\n", 2<<20) // over the packet's diff cap
	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gh.reviews[0].Body, "NOT_CHECKED") || !strings.Contains(gh.reviews[0].Body, "diff") {
		t.Errorf("review hides that part of the diff was never shown:\n%s", gh.reviews[0].Body)
	}
}

func TestRepoSkillsAreLoadedFromTheBaseAndTheWorkspaceIsTrusted(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, _, ws := setup(t, eng)
	r.LoadRepoSkills = true
	ws.extract = []string{".agents", "AGENTS.md"}

	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if !eng.req.TrustWorkspace {
		t.Error("the engine was not told to trust a workspace root that holds only base-branch rules")
	}
	if want := "b" + strings.Repeat("0", 39); ws.extracted.sha != want {
		t.Errorf("rules extracted from %q, want the base commit %q", ws.extracted.sha, want)
	}
	for _, want := range []string{"AGENTS.md", ".agents"} {
		if !contains(ws.extracted.paths, want) {
			t.Errorf("paths %v missing %q", ws.extracted.paths, want)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestRepoSkillsCanBeTurnedOff(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, _, ws := setup(t, eng)
	r.LoadRepoSkills = false
	ws.extract = []string{".agents"}

	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if eng.req.TrustWorkspace || ws.extracted.calls != 0 {
		t.Errorf("trust = %v, extract calls = %d, want neither when load_repo_skills is off", eng.req.TrustWorkspace, ws.extracted.calls)
	}
}

func TestFailedExtractionDegradesVisiblyInsteadOfTrustingAnythingElse(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, gh, ws := setup(t, eng)
	r.LoadRepoSkills = true
	ws.extractErr = errors.New("git archive failed")

	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatalf("Review() error = %v, want the review to go ahead without the skills", err)
	}
	if eng.req.TrustWorkspace {
		t.Error("workspace trusted although the base rules could not be copied")
	}
	if body := gh.reviews[0].Body; !strings.Contains(body, "NOT_CHECKED") || !strings.Contains(body, "skills") {
		t.Errorf("review does not say the repository's skills were not used:\n%s", body)
	}
}

func TestNothingToTrustWhenTheBaseHasNoRules(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, gh, ws := setup(t, eng)
	r.LoadRepoSkills = true
	ws.extract = nil

	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if eng.req.TrustWorkspace {
		t.Error("trusted a workspace with nothing from the base in it")
	}
	if strings.Contains(gh.reviews[0].Body, "NOT_CHECKED") {
		t.Errorf("a repository without rules is normal, but the review flags it:\n%s", gh.reviews[0].Body)
	}
}

func TestTheEngineIsToldTheCheckoutsScratchDirectory(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, _, ws := setup(t, eng)
	r.RunChecks = true
	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(ws.lastDir, "scratch")
	if !strings.Contains(eng.req.Prompt, want) {
		t.Errorf("the prompt does not name the checkout's scratch directory %q", want)
	}
}
