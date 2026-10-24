package review

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/poller"
	"github.com/linuxdynasty/reviewd/internal/poster"
)

// fakeGitHub serves one pull request and records what is posted.
type fakeGitHub struct {
	diff       string
	reviews    []github.ReviewRequest
	reactions  int
	createErr  error
	headSHA    string
	diffErr    error
	reviewedBy string
	// existing are reviews already on the pull request.
	existing []github.Review
	// branch is the repository's default branch; empty means "main".
	branch string
}

func (g *fakeGitHub) DefaultBranch(context.Context, string) (string, error) {
	if g.branch == "" {
		return "main", nil
	}
	return g.branch, nil
}

func (g *fakeGitHub) GetPull(context.Context, string, int) (github.PullDetail, error) {
	return github.PullDetail{PullRequest: github.PullRequest{Number: 7, Title: "t", HeadSHA: g.headSHA, BaseRef: "main", Author: "a"}, BaseSHA: "b" + strings.Repeat("0", 39)}, nil
}
func (g *fakeGitHub) GetDiff(context.Context, string, int) (string, error) { return g.diff, g.diffErr }
func (g *fakeGitHub) ListFiles(context.Context, string, int) ([]github.File, error) {
	return nil, nil
}
func (g *fakeGitHub) ListCheckRuns(context.Context, string, string) ([]github.CheckRun, error) {
	return nil, nil
}
func (g *fakeGitHub) ListReviews(context.Context, string, int) ([]github.Review, error) {
	return g.existing, nil
}
func (g *fakeGitHub) ListReviewComments(context.Context, string, int) ([]github.PRComment, error) {
	return nil, nil
}
func (g *fakeGitHub) CreateReview(_ context.Context, _ string, _ int, req github.ReviewRequest) (int64, error) {
	if g.createErr != nil {
		return 0, g.createErr
	}
	g.reviews = append(g.reviews, req)
	return 4242, nil
}
func (g *fakeGitHub) AddThumbsUp(context.Context, string, int) error { g.reactions++; return nil }

// fakeCheckout is a directory laid out like a real checkout.
type fakeCheckout struct {
	dir    string
	closed *int
	base   map[string]string
	files  map[string][]string
	// baseAsked is the commit ReadBase was asked for.
	baseAsked *string
	// extract is what ExtractBase reports; extracted records its arguments.
	extract    []string
	extractErr error
	extracted  *extractCall
}

type extractCall struct {
	sha   string
	paths []string
	calls int
}

func (c *fakeCheckout) WorkspaceDir() string { return c.dir }
func (c *fakeCheckout) Lines(p string) ([]string, bool) {
	l, ok := c.files[p]
	return l, ok
}
func (c *fakeCheckout) ReadBase(_ context.Context, sha string, _ []string) (map[string]string, error) {
	*c.baseAsked = sha
	return c.base, nil
}
func (c *fakeCheckout) ExtractBase(_ context.Context, sha string, paths []string) ([]string, error) {
	c.extracted.sha, c.extracted.paths = sha, paths
	c.extracted.calls++
	return c.extract, c.extractErr
}
func (c *fakeCheckout) Close() { *c.closed++ }

type fakeWorkspaces struct {
	t      *testing.T
	closed int
	err    error
	base   map[string]string
	// baseAsked is the commit the rules were read from.
	baseAsked  string
	extract    []string
	extractErr error
	extracted  extractCall
}

func (w *fakeWorkspaces) Checkout(_ context.Context, _ string, _ int, _ string) (Checkout, error) {
	if w.err != nil {
		return nil, w.err
	}
	dir := w.t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "repo"), 0o755); err != nil {
		w.t.Fatal(err)
	}
	return &fakeCheckout{dir: dir, closed: &w.closed, base: w.base, baseAsked: &w.baseAsked,
		extract: w.extract, extractErr: w.extractErr, extracted: &w.extracted,
		files: map[string][]string{"a.go": {"package a", "var added = 2", "var also = 3"}}}, nil
}

// recordingEngine returns a canned report and remembers what it was asked.
type recordingEngine struct {
	out []byte
	err error
	req engine.Request
	// sawPacket records whether the packet files existed when the engine ran.
	sawPacket bool
	sleep     time.Duration
}

func (e *recordingEngine) Review(ctx context.Context, req engine.Request) ([]byte, error) {
	e.req = req
	if _, err := os.Stat(filepath.Join(req.Workspace, "packet", "pr.md")); err == nil {
		e.sawPacket = true
	}
	if e.sleep > 0 {
		select {
		case <-time.After(e.sleep):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return e.out, e.err
}

const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

const sampleDiff = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,3 @@\n package a\n+var added = 2\n+var also = 3\n"

func report(findings string) []byte {
	return []byte(`{"verdict":"Reviewed.","proof_tier":"unit","summary":["scope clean"],"not_checked":[],"findings":[` + findings + `]}`)
}

const goodFinding = `{"severity":"P1","confidence":"high","class":"false-green-proof","title":"Asserts nothing",
 "file":"a.go","line":2,"quote":"var added = 2","contract":"must assert","verification":"read a_test.go","fix":"assert"}`

func setup(t *testing.T, eng *recordingEngine) (*Reviewer, *fakeGitHub, *fakeWorkspaces) {
	t.Helper()
	gh := &fakeGitHub{diff: sampleDiff, headSHA: head}
	ws := &fakeWorkspaces{t: t, base: map[string]string{"AGENTS.md": "Maintainer rule: use rg.\n"}}
	r := &Reviewer{
		GitHub: gh, Workspaces: ws, Self: "reviewd-bot",
		Engines: func(name string) (engine.Engine, error) {
			if name != "muse" {
				return nil, errors.New("unknown engine " + name)
			}
			return eng, nil
		},
		Timeout: time.Minute,
	}
	return r, gh, ws
}

var job = poller.Job{Repo: "o/r", PR: github.PullRequest{Number: 7, HeadSHA: head}, Engine: "muse", Model: "m1"}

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
	if _, err := r.Review(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(eng.req.Prompt, "re-push") {
		t.Error("re-push clause missing from the prompt")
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

func TestReviewIsRefusedWhenTheEngineOutputHoldsASecret(t *testing.T) {
	eng := &recordingEngine{out: []byte(`{"verdict":"found ghp_secret_value_for_the_test","proof_tier":"unit","summary":[],"not_checked":[],"findings":[]}`)}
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
