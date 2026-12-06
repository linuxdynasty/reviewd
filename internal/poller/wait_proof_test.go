package poller

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

type fakeFiles struct {
	mu    sync.Mutex
	byPR  map[int][]github.File
	err   error
	calls int
}

func (f *fakeFiles) ListFiles(_ context.Context, _ string, number int) ([]github.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	out := make([]github.File, len(f.byPR[number]))
	copy(out, f.byPR[number])
	return out, nil
}

type fakeRepoFiles struct {
	mu      sync.Mutex
	content map[string][]byte // key: "repo@ref:path"
	err     error
	calls   int
}

func (f *fakeRepoFiles) ReadRepoFile(_ context.Context, repo, ref, path string, _ int64) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, false, f.err
	}
	b, ok := f.content[repo+"@"+ref+":"+path]
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), b...), true, nil
}

func proofRepos(names ...string) []targets.Resolved {
	out := repos(names...)
	for i := range out {
		out[i].WaitForChecksScope = config.WaitForChecksScopeProof
	}
	return out
}

func prWithBase(n int, headSHA, baseRef, baseSHA, defaultBranch string) github.PullRequest {
	return github.PullRequest{
		Number:        n,
		Title:         "t",
		HeadSHA:       headSHA,
		BaseRef:       baseRef,
		BaseSHA:       baseSHA,
		DefaultBranch: defaultBranch,
	}
}

func TestProofScopeDocsOnlyDispatchesImmediately(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {prWithBase(1, "sha-docs", "main", "base1", "main")},
	}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-docs": {
			{Name: "deploy-preview", Status: "in_progress"},
			{Name: "go-race", Status: "queued"},
		},
	}}
	files := &fakeFiles{byPR: map[int][]github.File{
		1: {{Filename: "docs/guide.md", Status: "modified"}},
	}}
	rev := &fakeReviewer{result: Result{ReviewID: "r1"}}
	var buf bytes.Buffer
	p := newPoller(lister, store, rev)
	p.Log = slog.New(slog.NewTextHandler(&buf, nil))
	p.Checks = checks
	p.Files = files
	p.RepoProof = &fakeRepoFiles{}
	p.WaitForChecks = true

	st := p.PollOnce(context.Background(), proofRepos("o/r"))
	if st.Reviewed != 1 || st.WaitingForChecks != 0 {
		t.Fatalf("stats = %+v, want Reviewed=1 WaitingForChecks=0 for docs-only PR", st)
	}
	if !strings.Contains(buf.String(), "skipping unrelated pending CI checks in proof wait scope") {
		t.Errorf("log = %q, want skipping unrelated pending CI checks message", buf.String())
	}
}

func TestProofScopeWaitsOnlyForMatchingChecksAndCachesRequirements(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {prWithBase(2, "sha-go", "main", "base1", "main")},
	}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-go": {
			{Name: "go-test", Status: "in_progress"},
			{Name: "deploy-preview", Status: "in_progress"},
		},
	}}
	files := &fakeFiles{byPR: map[int][]github.File{
		2: {{Filename: "internal/foo/bar.go", Status: "modified"}},
	}}
	repoFiles := &fakeRepoFiles{}
	statuses := &fakeStatuses{}
	rev := &fakeReviewer{result: Result{ReviewID: "r2"}}
	var buf bytes.Buffer

	p := newPoller(lister, store, rev)
	p.Log = slog.New(slog.NewTextHandler(&buf, nil))
	p.Checks = checks
	p.Files = files
	p.RepoProof = repoFiles
	p.Statuses = statuses
	p.WaitForChecks = true

	// Cycle 1: waits for go-test, ignores deploy-preview.
	st := p.PollOnce(context.Background(), proofRepos("o/r"))
	if st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("cycle 1 stats = %+v, want WaitingForChecks=1 Reviewed=0", st)
	}
	if files.calls != 1 || repoFiles.calls != 1 {
		t.Fatalf("cycle 1 calls: files=%d repoFiles=%d, want 1 each", files.calls, repoFiles.calls)
	}
	if len(statuses.calls) != 1 || statuses.calls[0].status.Description != "waiting for proof CI checks" {
		t.Fatalf("statuses = %+v, want 'waiting for proof CI checks'", statuses.calls)
	}
	logged := buf.String()
	for _, want := range []string{"wait_scope=proof", "proof_requirements=focused-tests", "pending_checks=1", "unscoped_pending=1", "pending_names=go-test"} {
		if !strings.Contains(logged, want) {
			t.Errorf("log missing %q:\n%s", want, logged)
		}
	}

	// Cycle 2: still pending — uses cache with zero extra ListFiles / ReadRepoFile calls.
	st = p.PollOnce(context.Background(), proofRepos("o/r"))
	if st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("cycle 2 stats = %+v, want WaitingForChecks=1 Reviewed=0", st)
	}
	if files.calls != 1 || repoFiles.calls != 1 {
		t.Fatalf("cycle 2 calls: files=%d repoFiles=%d, want cached (1 each)", files.calls, repoFiles.calls)
	}

	// Cycle 3: go-test completes while deploy-preview is still running -> dispatches immediately.
	checks.runs["sha-go"][0] = github.CheckRun{Name: "go-test", Status: "completed", Conclusion: "success"}
	st = p.PollOnce(context.Background(), proofRepos("o/r"))
	if st.WaitingForChecks != 0 || st.Reviewed != 1 {
		t.Fatalf("cycle 3 stats = %+v, want Reviewed=1 once proof check completes", st)
	}
	if files.calls != 1 {
		t.Fatalf("cycle 3 files.calls = %d, want cached 1", files.calls)
	}
}

func TestProofScopeFastPathZeroPendingMakesZeroExtraAPICalls(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {prWithBase(3, "sha-done", "main", "base1", "main")},
	}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-done": {{Name: "go-test", Status: "completed", Conclusion: "success"}},
	}}
	files := &fakeFiles{byPR: map[int][]github.File{
		3: {{Filename: "internal/foo/bar.go", Status: "modified"}},
	}}
	repoFiles := &fakeRepoFiles{}
	rev := &fakeReviewer{result: Result{ReviewID: "r3"}}

	p := newPoller(lister, store, rev)
	p.Checks = checks
	p.Files = files
	p.RepoProof = repoFiles
	p.WaitForChecks = true

	st := p.PollOnce(context.Background(), proofRepos("o/r"))
	if st.Reviewed != 1 || st.WaitingForChecks != 0 {
		t.Fatalf("stats = %+v, want Reviewed=1", st)
	}
	if files.calls != 0 || repoFiles.calls != 0 {
		t.Fatalf("fast path called files=%d repoFiles=%d, want 0 each", files.calls, repoFiles.calls)
	}
}

func TestProofScopeTimeoutDispatchesWithProofContext(t *testing.T) {
	store := newStore()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {prWithBase(4, "sha-to", "main", "base1", "main")},
	}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-to": {{Name: "go-test", Status: "in_progress"}},
	}}
	files := &fakeFiles{byPR: map[int][]github.File{
		4: {{Filename: "a.go", Status: "modified"}},
	}}
	rev := &fakeReviewer{result: Result{ReviewID: "r4"}}
	var buf bytes.Buffer

	p := newPoller(lister, store, rev)
	p.Log = slog.New(slog.NewTextHandler(&buf, nil))
	p.Checks = checks
	p.Files = files
	p.WaitForChecks = true
	p.WaitForChecksTimeout = 10 * time.Minute
	p.Now = func() time.Time { return now }

	if st := p.PollOnce(context.Background(), proofRepos("o/r")); st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("t=0 stats = %+v, want waiting", st)
	}
	now = now.Add(11 * time.Minute)
	if st := p.PollOnce(context.Background(), proofRepos("o/r")); st.WaitingForChecks != 0 || st.Reviewed != 1 {
		t.Fatalf("t=11m stats = %+v, want dispatch after timeout", st)
	}
	if !strings.Contains(buf.String(), "wait_scope=proof") {
		t.Errorf("timeout log missing wait_scope=proof:\n%s", buf.String())
	}
}

func TestProofScopeNilFilesFallsBackToAllAndWarnsOnce(t *testing.T) {
	store := newStore()
	lister := &fakeLister{prs: map[string][]github.PullRequest{
		"o/r": {prWithBase(5, "sha-nil", "main", "base1", "main")},
	}}
	checks := &fakeChecks{runs: map[string][]github.CheckRun{
		"sha-nil": {{Name: "deploy-preview", Status: "in_progress"}},
	}}
	var buf bytes.Buffer
	p := newPoller(lister, store, &fakeReviewer{})
	p.Log = slog.New(slog.NewTextHandler(&buf, nil))
	p.Checks = checks
	p.WaitForChecks = true

	for i := 0; i < 2; i++ {
		st := p.PollOnce(context.Background(), proofRepos("o/r"))
		if st.WaitingForChecks != 1 || st.Reviewed != 0 {
			t.Fatalf("cycle %d stats = %+v, want fail-closed wait when Files is nil", i, st)
		}
	}
	if got := strings.Count(buf.String(), "falling back to all checks"); got != 1 {
		t.Errorf("warning logged %d times, want 1", got)
	}
}

func TestProofScopeTransientErrorsFailClosedWithoutBurningAttempts(t *testing.T) {
	t.Run("ListFiles rate limit defers without burning attempts", func(t *testing.T) {
		store := newStore()
		lister := &fakeLister{prs: map[string][]github.PullRequest{
			"o/r": {prWithBase(6, "sha-rl", "main", "base1", "main")},
		}}
		checks := &fakeChecks{runs: map[string][]github.CheckRun{
			"sha-rl": {{Name: "deploy-preview", Status: "in_progress"}},
		}}
		files := &fakeFiles{
			byPR: map[int][]github.File{6: {{Filename: "docs/readme.md"}}},
			err:  &github.RateLimitError{RetryAfter: 30 * time.Second},
		}
		rev := &fakeReviewer{result: Result{ReviewID: "r6"}}
		p := newPoller(lister, store, rev)
		p.Checks = checks
		p.Files = files
		p.WaitForChecks = true
		p.MaxAttempts = 1

		st := p.PollOnce(context.Background(), proofRepos("o/r"))
		if st.WaitingForChecks != 1 || st.Failed != 0 || st.GivenUp != 0 || st.Backoff != 30*time.Second {
			t.Fatalf("rate-limit stats = %+v, want WaitingForChecks=1 Backoff=30s Failed=0 GivenUp=0", st)
		}
		files.err = nil
		st = p.PollOnce(context.Background(), proofRepos("o/r"))
		if st.Reviewed != 1 || st.WaitingForChecks != 0 {
			t.Fatalf("recovery stats = %+v, want Reviewed=1", st)
		}
	})

	t.Run("ReadRepoFile transient error fails closed and is not cached", func(t *testing.T) {
		store := newStore()
		lister := &fakeLister{prs: map[string][]github.PullRequest{
			"o/r": {prWithBase(7, "sha-rerr", "main", "base1", "main")},
		}}
		checks := &fakeChecks{runs: map[string][]github.CheckRun{
			"sha-rerr": {{Name: "custom-e2e", Status: "in_progress"}},
		}}
		files := &fakeFiles{byPR: map[int][]github.File{
			7: {{Filename: "docs/readme.md"}},
		}}
		repoFiles := &fakeRepoFiles{
			content: map[string][]byte{
				"o/r@base1:.reviewd.toml": []byte("[[proof_rules]]\nid = \"doc-e2e\"\ntier = \"e2e\"\nwhy = \"Check docs.\"\npaths = [\"docs/**\"]\ncheck_patterns = [\"custom-e2e\"]\n"),
			},
			err: errors.New("github 502"),
		}
		rev := &fakeReviewer{result: Result{ReviewID: "r7"}}
		p := newPoller(lister, store, rev)
		p.Checks = checks
		p.Files = files
		p.RepoProof = repoFiles
		p.WaitForChecks = true
		p.MaxAttempts = 1

		st := p.PollOnce(context.Background(), proofRepos("o/r"))
		if st.WaitingForChecks != 1 || st.Failed != 0 || st.GivenUp != 0 {
			t.Fatalf("transient ReadRepoFile stats = %+v, want WaitingForChecks=1 Failed=0 GivenUp=0", st)
		}
		// Recovery: transient error was NOT cached, so custom-e2e rule now loads and waits.
		repoFiles.err = nil
		st = p.PollOnce(context.Background(), proofRepos("o/r"))
		if st.WaitingForChecks != 1 || st.Reviewed != 0 {
			t.Fatalf("after recovery stats = %+v, want WaitingForChecks=1 for custom-e2e", st)
		}
		if repoFiles.calls != 2 {
			t.Errorf("repoFiles.calls = %d, want 2 (retry after transient error)", repoFiles.calls)
		}
	})
}

func TestProofScopeNeverBypassesExternalPRGateOrWorkflowApproval(t *testing.T) {
	t.Run("ci_or_comment keeps all-scope check wait on docs-only external PR", func(t *testing.T) {
		store := newStore()
		extPR := prWithBase(8, "sha-ext", "main", "base1", "main")
		extPR.Author = "stranger"
		extPR.AuthorAssociation = "FIRST_TIME_CONTRIBUTOR"
		lister := &fakeLister{prs: map[string][]github.PullRequest{"o/r": {extPR}}}
		checks := &fakeChecks{runs: map[string][]github.CheckRun{
			"sha-ext": {{Name: "deploy-preview", Status: "in_progress"}},
		}}
		files := &fakeFiles{byPR: map[int][]github.File{
			8: {{Filename: "docs/readme.md"}},
		}}
		rev := &fakeReviewer{result: Result{ReviewID: "r8"}}
		p := newPoller(lister, store, rev)
		p.Checks = checks
		p.Comments = &fakeComments{byPR: map[int][]github.IssueComment{}}
		p.Files = files
		p.WaitForChecks = true

		rlist := gatedRepo(config.ExternalPRTriggerCIOrComment, []string{"@owner"})
		rlist[0].WaitForChecksScope = config.WaitForChecksScopeProof

		st := p.PollOnce(context.Background(), rlist)
		if st.WaitingForChecks != 1 || st.Reviewed != 0 {
			t.Fatalf("external PR stats = %+v, want WaitingForChecks=1 Reviewed=0 (must not bypass gate)", st)
		}
		if files.calls != 0 {
			t.Errorf("files.calls = %d, want 0 (gate uses all-scope checks)", files.calls)
		}
	})

	t.Run("action_required workflow still holds docs-only PR in proof scope", func(t *testing.T) {
		store := newStore()
		lister := &fakeLister{prs: map[string][]github.PullRequest{
			"o/r": {prWithBase(9, "sha-wf", "main", "base1", "main")},
		}}
		files := &fakeFiles{byPR: map[int][]github.File{
			9: {{Filename: "docs/readme.md"}},
		}}
		p := newPoller(lister, store, &fakeReviewer{})
		p.Workflows = &fakeWorkflows{waiting: map[string]bool{"sha-wf": true}}
		p.Checks = &fakeChecks{runs: map[string][]github.CheckRun{}}
		p.Files = files
		p.WaitForChecks = true

		st := p.PollOnce(context.Background(), proofRepos("o/r"))
		if st.WaitingForChecks != 1 || st.Reviewed != 0 {
			t.Fatalf("action_required stats = %+v, want WaitingForChecks=1 Reviewed=0", st)
		}
		if files.calls != 0 {
			t.Errorf("files.calls = %d, want 0 while awaiting workflow approval", files.calls)
		}
	})
}
