package poller

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

func TestProofScopeWaitsForUpstreamPlannerBeforeProofChecksExist(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {prWithBase(10, "sha-plan", "main", "base1", "main")},
	}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		// Only the workflow planner exists right after push; go-core/go-race
		// have not been created yet.
		"sha-plan": {
			{Name: "pr-plan", Status: "in_progress"},
		},
	}}
	files := &fakeFiles{byPR: map[int][]github.File{
		10: {{Filename: "internal/foo/bar.go", Status: "modified"}},
	}}
	statuses := &fakeStatuses{}
	rev := &fakeReviewer{result: Result{ReviewID: "r10"}}
	var buf bytes.Buffer

	p := newPoller(lister, store, rev)
	p.Log = slog.New(slog.NewTextHandler(&buf, nil))
	p.Checks = checks
	p.Files = files
	p.RepoProof = &fakeRepoFiles{}
	p.Statuses = statuses
	p.WaitForChecks = true

	// Cycle 1: pr-plan is pending and zero proof-matching checks exist yet -> MUST wait.
	st := p.PollOnce(context.Background(), proofRepos("o/r"))
	if st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("cycle 1 (pr-plan pending) stats = %+v, want WaitingForChecks=1 Reviewed=0", st)
	}
	if len(statuses.calls) != 1 || statuses.calls[0].status.Description != "waiting for proof CI checks" {
		t.Fatalf("statuses = %+v, want 'waiting for proof CI checks'", statuses.calls)
	}

	// Cycle 2: pr-plan finished and fanned out Detect code changes (still 0 proof checks) -> MUST wait.
	checks.runs["sha-plan"] = []github.CheckRun{
		{Name: "pr-plan", Status: "completed", Conclusion: "success"},
		{Name: "Detect code changes", Status: "in_progress"},
	}
	st = p.PollOnce(context.Background(), proofRepos("o/r"))
	if st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("cycle 2 (Detect code changes pending) stats = %+v, want WaitingForChecks=1 Reviewed=0", st)
	}

	// Cycle 3: Detect code changes finished and fanned out go-core + deploy-preview -> waits on go-core.
	checks.runs["sha-plan"] = []github.CheckRun{
		{Name: "pr-plan", Status: "completed", Conclusion: "success"},
		{Name: "Detect code changes", Status: "completed", Conclusion: "success"},
		{Name: "go-core", Status: "in_progress"},
		{Name: "deploy-preview", Status: "in_progress"},
	}
	st = p.PollOnce(context.Background(), proofRepos("o/r"))
	if st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("cycle 3 (go-core pending) stats = %+v, want WaitingForChecks=1 Reviewed=0", st)
	}

	// Cycle 4: go-core completed while deploy-preview still runs -> dispatches immediately.
	checks.runs["sha-plan"][2] = github.CheckRun{Name: "go-core", Status: "completed", Conclusion: "success"}
	st = p.PollOnce(context.Background(), proofRepos("o/r"))
	if st.WaitingForChecks != 0 || st.Reviewed != 1 {
		t.Fatalf("cycle 4 (go-core complete, deploy-preview pending) stats = %+v, want Reviewed=1 WaitingForChecks=0", st)
	}
	if !strings.Contains(buf.String(), "skipping unrelated pending CI checks in proof wait scope") {
		t.Errorf("log missing skip message after proof check completed:\n%s", buf.String())
	}
}

func TestProofScopeNonCheckEvidencedRequirementDoesNotWaitOnUnrelatedChecks(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {prWithBase(11, "sha-flow", "main", "base1", "main")},
	}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-flow": {{Name: "deploy-preview", Status: "in_progress"}},
	}}
	// A workflow YAML change owes only flow-diagram, which has no CI CheckPatterns.
	files := &fakeFiles{byPR: map[int][]github.File{
		11: {{Filename: ".github/workflows/ci.yml", Status: "modified"}},
	}}
	rev := &fakeReviewer{result: Result{ReviewID: "r11"}}

	p := newPoller(lister, store, rev)
	p.Checks = checks
	p.Files = files
	p.RepoProof = &fakeRepoFiles{}
	p.WaitForChecks = true

	st := p.PollOnce(context.Background(), proofRepos("o/r"))
	if st.Reviewed != 1 || st.WaitingForChecks != 0 {
		t.Fatalf("stats = %+v, want Reviewed=1 WaitingForChecks=0 when no requirement has CI check patterns", st)
	}
}

func TestProofScopeDocsOnlyStillSkipsPendingPlanner(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {prWithBase(12, "sha-docs-plan", "main", "base1", "main")},
	}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-docs-plan": {{Name: "pr-plan", Status: "in_progress"}},
	}}
	files := &fakeFiles{byPR: map[int][]github.File{
		12: {{Filename: "docs/guide.md", Status: "modified"}},
	}}
	rev := &fakeReviewer{result: Result{ReviewID: "r12"}}

	p := newPoller(lister, store, rev)
	p.Checks = checks
	p.Files = files
	p.RepoProof = &fakeRepoFiles{}
	p.WaitForChecks = true

	st := p.PollOnce(context.Background(), proofRepos("o/r"))
	if st.Reviewed != 1 || st.WaitingForChecks != 0 {
		t.Fatalf("stats = %+v, want Reviewed=1 WaitingForChecks=0 for docs-only PR even while pr-plan runs", st)
	}
}

func TestIsPlannerCheckRequiresWholeWords(t *testing.T) {
	for _, wantMatch := range []string{
		"pr-plan",
		"Detect code changes",
		"call-docker-publish-pr / changes",
		"build_matrix",
		"CI / setup",
		"changed-files",
		"Check changed files",
		"change-detection",
		"selective-checks",
	} {
		if !isPlannerCheck(wantMatch) {
			t.Errorf("isPlannerCheck(%q) = false, want true", wantMatch)
		}
	}
	for _, wantNoMatch := range []string{
		"repo-only-lane",
		"deploy-preview",
		"explanation-lint",
		"transplant-check",
		"exchange-rates",
	} {
		if isPlannerCheck(wantNoMatch) {
			t.Errorf("isPlannerCheck(%q) = true, want false", wantNoMatch)
		}
	}
}

func TestProofScopePlannerWaitIgnoresSubstringCompletedCheckAndArtifactOnlyRule(t *testing.T) {
	t.Run("completed deploy-latest does not falsely suppress pr-plan wait", func(t *testing.T) {
		store := newStore()
		lister := &fakeLister{prs: map[string][]github.PullRequest{
			"o/r": {prWithBase(13, "sha-substr", "main", "base1", "main")},
		}}
		// "deploy-latest" contains "test" as a substring inside "latest", NOT as a whole word.
		checks := &fakeChecks{runs: map[string][]github.CheckRun{
			"sha-substr": {
				{Name: "deploy-latest", Status: "completed", Conclusion: "success"},
				{Name: "pr-plan", Status: "in_progress"},
			},
		}}
		files := &fakeFiles{byPR: map[int][]github.File{
			13: {{Filename: "internal/foo/bar.go", Status: "modified"}},
		}}
		p := newPoller(lister, store, &fakeReviewer{})
		p.Checks = checks
		p.Files = files
		p.RepoProof = &fakeRepoFiles{}
		p.WaitForChecks = true

		st := p.PollOnce(context.Background(), proofRepos("o/r"))
		if st.WaitingForChecks != 1 || st.Reviewed != 0 {
			t.Fatalf("stats = %+v, want WaitingForChecks=1 (deploy-latest is not a whole-word test check)", st)
		}
	})

	t.Run("artifact-only custom rule does not wait on planner job", func(t *testing.T) {
		store := newStore()
		lister := &fakeLister{prs: map[string][]github.PullRequest{
			"o/r": {prWithBase(14, "sha-art", "main", "base1", "main")},
		}}
		checks := &fakeChecks{runs: map[string][]github.CheckRun{
			"sha-art": {{Name: "pr-plan", Status: "in_progress"}},
		}}
		files := &fakeFiles{byPR: map[int][]github.File{
			14: {{Filename: "docs/ui-note.md", Status: "modified"}},
		}}
		rev := &fakeReviewer{result: Result{ReviewID: "r14"}}
		p := newPoller(lister, store, rev)
		p.Checks = checks
		p.Files = files
		p.RepoProof = &fakeRepoFiles{}
		p.WaitForChecks = true

		rlist := proofRepos("o/r")
		rlist[0].ProofRules = []proofreq.Rule{{
			ID: "doc-screenshot", Tier: "e2e", Why: "Attach screenshot.",
			Paths: []string{"docs/**"}, RequireArtifact: []string{"screenshot"},
		}}
		st := p.PollOnce(context.Background(), rlist)
		if st.Reviewed != 1 || st.WaitingForChecks != 0 {
			t.Fatalf("stats = %+v, want Reviewed=1 for artifact-only rule with no check_patterns", st)
		}
	})
}
