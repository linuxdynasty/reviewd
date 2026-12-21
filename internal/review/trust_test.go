package review

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/poster"
)

func TestRulesAndSkillsFromANonDefaultBaseBranchAreNotTrusted(t *testing.T) {
	// A pull request stacked on another branch has a base that nobody reviewed.
	eng := &recordingEngine{out: report("")}
	r, gh, ws := setup(t, eng)
	r.LoadRepoSkills = true
	gh.branch = "trunk" // the pull request's base is "main"
	ws.extract = []string{".agents"}

	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if eng.req.TrustWorkspace || ws.extracted.calls != 0 {
		t.Errorf("trust = %v, extract calls = %d, want neither for a base that is not the default branch", eng.req.TrustWorkspace, ws.extracted.calls)
	}
	if strings.Contains(eng.req.Prompt, "Maintainer rule: use rg.") {
		t.Error("rules from a non-default base reached the prompt")
	}
	if body := gh.reviews[0].Body; !strings.Contains(body, "NOT_CHECKED") || !strings.Contains(body, "default branch") {
		t.Errorf("the review does not say why the repository's rules were not used:\n%s", body)
	}
}

func TestAHeadAlreadyReviewedByReviewdIsNotReviewedAgain(t *testing.T) {
	eng := &recordingEngine{out: report(goodFinding)}
	r, gh, ws := setup(t, eng)
	r.SkipIfPosted = true
	gh.existing = []github.Review{
		{ID: 31, Author: "reviewd-bot", CommitSHA: head, Body: "verdict\n\n" + poster.Marker(head)},
	}
	res, err := r.Review(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	if res.ReviewID != "31" {
		t.Errorf("result = %+v, want the existing review's id so the ledger can record it", res)
	}
	if eng.req.Prompt != "" || len(gh.reviews) != 0 {
		t.Error("the engine ran or a second review was posted although this head was already reviewed")
	}
	if ws.closed != 1 {
		t.Errorf("checkout closed %d times, want 1", ws.closed)
	}
}

func TestOnlyReviewdsOwnMarkedReviewOfThisHeadCountsAsPosted(t *testing.T) {
	for name, existing := range map[string][]github.Review{
		"someone else with the marker":      {{ID: 1, Author: "teammate", CommitSHA: head, Body: poster.Marker(head)}},
		"reviewd's review, other head":      {{ID: 2, Author: "reviewd-bot", CommitSHA: "old", Body: poster.Marker("old")}},
		"reviewd's review without a marker": {{ID: 3, Author: "reviewd-bot", CommitSHA: head, Body: "an old daemon review"}},
		"marker for another head, same sha": {{ID: 4, Author: "reviewd-bot", CommitSHA: head, Body: poster.Marker("other")}},
	} {
		t.Run(name, func(t *testing.T) {
			eng := &recordingEngine{out: report("")}
			r, gh, _ := setup(t, eng)
			r.SkipIfPosted = true
			gh.existing = existing
			if _, err := r.Review(context.Background(), job); err != nil {
				t.Fatal(err)
			}
			if len(gh.reviews) != 1 {
				t.Errorf("posted %d reviews, want 1: this was not a review by reviewd of this head", len(gh.reviews))
			}
		})
	}
}

func TestADryRunReviewsEvenWhenTheHeadWasAlreadyReviewed(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, gh, _ := setup(t, eng)
	r.SkipIfPosted = false
	gh.existing = []github.Review{{ID: 31, Author: "reviewd-bot", CommitSHA: head, Body: poster.Marker(head)}}
	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if eng.req.Prompt == "" {
		t.Error("the engine did not run")
	}
}

func TestJobRereviewBypassesSkipIfPosted(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, gh, _ := setup(t, eng)
	r.SkipIfPosted = true
	gh.existing = []github.Review{{ID: 31, Author: "reviewd-bot", CommitSHA: head, Body: poster.Marker(head)}}
	rr := job
	rr.Rereview = true
	if _, err := r.Review(context.Background(), rr); err != nil {
		t.Fatal(err)
	}
	if eng.req.Prompt == "" || len(gh.reviews) != 1 {
		t.Errorf("prompt empty=%v reviews=%d, want fresh review posted when Job.Rereview is true", eng.req.Prompt == "", len(gh.reviews))
	}
}

func TestReviewIsRefusedWhenTheEngineOutputHoldsASecret(t *testing.T) {
	eng := &recordingEngine{out: []byte(`{"verdict":"found ghp_secret_value_for_the_test","proof_tier":"unit","summary":[],"proof":[` + satisfiedFocusedTestsProof + `],"not_checked":[],"findings":[]}`)}
	r, gh, ws := setup(t, eng)
	r.Secrets = []string{"ghp_secret_value_for_the_test"}
	_, err := r.Review(context.Background(), job)
	if !errors.Is(err, poster.ErrSecretInOutput) {
		t.Fatalf("Review() error = %v, want ErrSecretInOutput", err)
	}
	if len(gh.reviews) != 0 || gh.reactions != 0 || ws.closed != 1 {
		t.Errorf("posted %d, reacted %d, closed %d", len(gh.reviews), gh.reactions, ws.closed)
	}
}
