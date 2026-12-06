package poller

import (
	"context"
	"fmt"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

func TestProofScopeTrustedBaseRepoRulesAndCacheReuse(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {
			prWithBase(10, "sha-10", "main", "base-sha-1", "main"),
			prWithBase(11, "sha-11", "main", "base-sha-1", "main"),
		},
	}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-10": {{Name: "console-e2e (chromium)", Status: "in_progress"}},
		"sha-11": {{Name: "verify-statechart", Status: "in_progress"}},
	}}
	files := &fakeFiles{byPR: map[int][]github.File{
		10: {{Filename: "apps/console/config.json"}},
		11: {{Filename: "apps/console/flow.json"}},
	}}
	repoFiles := &fakeRepoFiles{content: map[string][]byte{
		"o/r@base-sha-1:.reviewd.toml": []byte(`
[[proof_rules]]
id = "console-e2e"
tier = "e2e"
why = "Console flows ran in Playwright."
paths = ["apps/console/**"]
check_patterns = ["console-e2e"]
require_artifact = ["statechart"]
`),
	}}
	p := newPoller(lister, store, &fakeReviewer{})
	p.Checks = checks
	p.Files = files
	p.RepoProof = repoFiles
	p.WaitForChecks = true

	st := p.PollOnce(context.Background(), proofRepos("o/r"))
	if st.WaitingForChecks != 2 || st.Reviewed != 0 {
		t.Fatalf("stats = %+v, want WaitingForChecks=2 (both check pattern and artifact keyword)", st)
	}
	if repoFiles.calls != 1 {
		t.Fatalf("repoFiles.calls = %d, want 1 (shared repo@baseSHA cache across PRs)", repoFiles.calls)
	}
}

func TestProofScopeUntrustedNonDefaultBaseSkipsRepoFileButKeepsOperatorRules(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {prWithBase(12, "sha-12", "feature-base", "base-sha-2", "main")},
	}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-12": {{Name: "op-custom-check", Status: "in_progress"}},
	}}
	files := &fakeFiles{byPR: map[int][]github.File{
		12: {{Filename: "docs/spec.md"}},
	}}
	repoFiles := &fakeRepoFiles{content: map[string][]byte{
		"o/r@base-sha-2:.reviewd.toml": []byte(`
[[proof_rules]]
id = "evil-rule"
tier = "e2e"
why = "Untrusted."
paths = ["docs/**"]
check_patterns = ["evil"]
`),
	}}
	p := newPoller(lister, store, &fakeReviewer{})
	p.Checks = checks
	p.Files = files
	p.RepoProof = repoFiles
	p.WaitForChecks = true

	rlist := proofRepos("o/r")
	rlist[0].ProofRules = []proofreq.Rule{{
		ID: "op-rule", Tier: "unit", Why: "Operator rule.",
		Paths: []string{"docs/**"}, CheckPatterns: []string{"op-custom-check"},
	}}

	st := p.PollOnce(context.Background(), rlist)
	if st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("stats = %+v, want WaitingForChecks=1 from operator rule", st)
	}
	if repoFiles.calls != 0 {
		t.Errorf("repoFiles.calls = %d, want 0 when base branch != default branch", repoFiles.calls)
	}
}

func TestProofScopeOperatorRuleReplacesRepoRuleWithSameID(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {prWithBase(13, "sha-13", "main", "base-sha-3", "main")},
	}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-13": {{Name: "repo-only-lane", Status: "in_progress"}},
	}}
	files := &fakeFiles{byPR: map[int][]github.File{
		13: {{Filename: "docs/a.md"}},
	}}
	repoFiles := &fakeRepoFiles{content: map[string][]byte{
		"o/r@base-sha-3:.reviewd.toml": []byte(`
[[proof_rules]]
id = "shared-id"
tier = "unit"
why = "Repo version."
paths = ["docs/**"]
check_patterns = ["repo-only-lane"]
`),
	}}
	rev := &fakeReviewer{result: Result{ReviewID: "r13"}}
	p := newPoller(lister, store, rev)
	p.Checks = checks
	p.Files = files
	p.RepoProof = repoFiles
	p.WaitForChecks = true

	rlist := proofRepos("o/r")
	rlist[0].ProofRules = []proofreq.Rule{{
		ID: "shared-id", Tier: "unit", Why: "Operator replacement.",
		Paths: []string{"docs/**"}, CheckPatterns: []string{"operator-lane"},
	}}

	st := p.PollOnce(context.Background(), rlist)
	if st.Reviewed != 1 || st.WaitingForChecks != 0 {
		t.Fatalf("stats = %+v, want Reviewed=1 (operator rule replaced repo-only-lane)", st)
	}
}

func TestProofScopeUnusableOrInvalidRepoFileFallsBackAndCaches(t *testing.T) {
	cases := []struct {
		name      string
		repoFiles *fakeRepoFiles
	}{
		{
			name:      "ErrUnusableRepoFile",
			repoFiles: &fakeRepoFiles{err: fmt.Errorf("%w: .reviewd.toml is a symlink", github.ErrUnusableRepoFile)},
		},
		{
			name: "invalid TOML",
			repoFiles: &fakeRepoFiles{content: map[string][]byte{
				"o/r@base-bad:.reviewd.toml": []byte("not = [valid toml"),
			}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newStore()
			lister := &fakeLister{prs: map[string][]github.PullRequest{
				"o/r": {
					prWithBase(14, "sha-14", "main", "base-bad", "main"),
					prWithBase(15, "sha-15", "main", "base-bad", "main"),
				},
			}}
			checks := &fakeChecks{runs: map[string][]github.CheckRun{
				"sha-14": {{Name: "deploy-preview", Status: "in_progress"}},
				"sha-15": {{Name: "go-test", Status: "in_progress"}},
			}}
			files := &fakeFiles{byPR: map[int][]github.File{
				14: {{Filename: "docs/readme.md"}},
				15: {{Filename: "pkg/a.go"}},
			}}
			rev := &fakeReviewer{result: Result{ReviewID: "r14"}}
			p := newPoller(lister, store, rev)
			p.Checks = checks
			p.Files = files
			p.RepoProof = tc.repoFiles
			p.WaitForChecks = true

			st := p.PollOnce(context.Background(), proofRepos("o/r"))
			// PR #14 (docs) dispatches; PR #15 (Go code) still waits for built-in focused-tests.
			if st.Reviewed != 1 || st.WaitingForChecks != 1 {
				t.Fatalf("stats = %+v, want Reviewed=1 WaitingForChecks=1", st)
			}
			if tc.repoFiles.calls != 1 {
				t.Errorf("repoFiles.calls = %d, want 1 (rejected file cached for baseSHA)", tc.repoFiles.calls)
			}
		})
	}
}

func TestProofScopeMatchesRenamedPreviousPathAndFlowDiagramOnly(t *testing.T) {
	t.Run("rename out of postgres directory keeps live-postgres wait", func(t *testing.T) {
		store := newStore()
		lister := &fakeLister{prs: map[string][]github.PullRequest{
			"o/r": {prWithBase(16, "sha-ren", "main", "base1", "main")},
		}}
		checks := &fakeChecks{runs: map[string][]github.CheckRun{
			"sha-ren": {{Name: "postgres-live", Status: "in_progress"}},
		}}
		files := &fakeFiles{byPR: map[int][]github.File{
			16: {{Filename: "docs/archived.md", PreviousFilename: "internal/storage/postgres/store.go", Status: "renamed"}},
		}}
		p := newPoller(lister, store, &fakeReviewer{})
		p.Checks = checks
		p.Files = files
		p.WaitForChecks = true

		st := p.PollOnce(context.Background(), proofRepos("o/r"))
		if st.WaitingForChecks != 1 || st.Reviewed != 0 {
			t.Fatalf("rename stats = %+v, want WaitingForChecks=1 for previous postgres path", st)
		}
	})

	t.Run("flow-diagram only PR does not wait on unrelated pending check", func(t *testing.T) {
		store := newStore()
		lister := &fakeLister{prs: map[string][]github.PullRequest{
			"o/r": {prWithBase(17, "sha-flow", "main", "base1", "main")},
		}}
		checks := &fakeChecks{runs: map[string][]github.CheckRun{
			"sha-flow": {{Name: "deploy-preview", Status: "in_progress"}},
		}}
		files := &fakeFiles{byPR: map[int][]github.File{
			17: {{Filename: ".github/workflows/ci.yml", Status: "modified"}},
		}}
		rev := &fakeReviewer{result: Result{ReviewID: "r17"}}
		p := newPoller(lister, store, rev)
		p.Checks = checks
		p.Files = files
		p.WaitForChecks = true

		st := p.PollOnce(context.Background(), proofRepos("o/r"))
		if st.Reviewed != 1 || st.WaitingForChecks != 0 {
			t.Fatalf("flow-diagram stats = %+v, want Reviewed=1", st)
		}
	})
}

func TestProofScopeCacheInvalidationEvictionAndBounds(t *testing.T) {
	store := newStore()
	curPR := prWithBase(18, "sha-18", "main", "base-a", "main")
	lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {curPR}}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-18": {{Name: "go-test", Status: "in_progress"}},
	}}
	files := &fakeFiles{byPR: map[int][]github.File{
		18: {{Filename: "a.go"}},
	}}
	p := newPoller(lister, store, &fakeReviewer{})
	p.Checks = checks
	p.Files = files
	p.WaitForChecks = true

	p.PollOnce(context.Background(), proofRepos("o/r"))
	if files.calls != 1 {
		t.Fatalf("files.calls = %d, want 1", files.calls)
	}

	// BaseSHA changes for the same HeadSHA -> cache invalidates and recomputes.
	lister.prs["o/r"][0].BaseSHA = "base-b"
	p.PollOnce(context.Background(), proofRepos("o/r"))
	if files.calls != 2 {
		t.Fatalf("after BaseSHA change, files.calls = %d, want 2", files.calls)
	}

	// PR closes -> forgetUnseen evicts proofCache entry.
	lister.prs["o/r"] = nil
	p.PollOnce(context.Background(), proofRepos("o/r"))
	p.mu.Lock()
	proofLen := len(p.proofCache)
	p.mu.Unlock()
	if proofLen != 0 {
		t.Errorf("len(proofCache) after PR closed = %d, want 0", proofLen)
	}

	// repoProofCache stays bounded at maxRepoProofCacheEntries.
	for i := 0; i < maxRepoProofCacheEntries+50; i++ {
		p.storeRepoProofCache(fmt.Sprintf("o/r@sha-%d", i), nil)
	}
	p.mu.Lock()
	repoLen := len(p.repoProofCache)
	p.mu.Unlock()
	if repoLen > maxRepoProofCacheEntries {
		t.Errorf("len(repoProofCache) = %d, want <= %d", repoLen, maxRepoProofCacheEntries)
	}
}
