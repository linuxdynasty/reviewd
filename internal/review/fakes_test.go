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
	"github.com/linuxdynasty/reviewd/internal/workspace"
)

// fakeGitHub serves one pull request and records what is posted.
type fakeGitHub struct {
	diff      string
	files     []github.File
	reviews   []github.ReviewRequest
	reactions int
	createErr error
	headSHA   string
	diffErr   error
	// existing are reviews already on the pull request.
	existing []github.Review
	// branch is the repository's default branch; empty means "main".
	branch string
	// fork makes the pull request come from another repository.
	fork bool
	// checks are the CI check runs on the head.
	checks []github.CheckRun
}

func (g *fakeGitHub) DefaultBranch(context.Context, string) (string, error) {
	if g.branch == "" {
		return "main", nil
	}
	return g.branch, nil
}

func (g *fakeGitHub) GetPull(context.Context, string, int) (github.PullDetail, error) {
	return github.PullDetail{PullRequest: github.PullRequest{Number: 7, Title: "t", HeadSHA: g.headSHA, BaseRef: "main", BaseSHA: "b" + strings.Repeat("0", 39), Author: "a"}, FromFork: g.fork}, nil
}
func (g *fakeGitHub) GetDiff(context.Context, string, int) (string, error) { return g.diff, g.diffErr }
func (g *fakeGitHub) ListFiles(context.Context, string, int) ([]github.File, error) {
	return g.files, nil
}
func (g *fakeGitHub) ListCheckRuns(context.Context, string, string) ([]github.CheckRun, error) {
	return g.checks, nil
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
	// modified and modifiedErr are what Modified reports.
	modified    []string
	modifiedErr error
	// goCache and goCacheCalls record PrepareGoCache calls.
	goCache      workspace.GoCache
	goCacheCalls *[]goCacheCall
}

type goCacheCall struct {
	baseSHA   string
	allowWarm bool
}

type extractCall struct {
	sha   string
	paths []string
	calls int
}

func (c *fakeCheckout) WorkspaceDir() string { return c.dir }
func (c *fakeCheckout) ScratchDir() string   { return filepath.Join(c.dir, "scratch") }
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
func (c *fakeCheckout) Modified(context.Context) ([]string, error) {
	return c.modified, c.modifiedErr
}
func (c *fakeCheckout) PrepareGoCache(_ context.Context, baseSHA string, allowWarm bool) workspace.GoCache {
	*c.goCacheCalls = append(*c.goCacheCalls, goCacheCall{baseSHA: baseSHA, allowWarm: allowWarm})
	return c.goCache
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
	// modified and modifiedErr are what each checkout's Modified reports.
	modified    []string
	modifiedErr error
	// goCache and goCacheCalls configure and record PrepareGoCache calls.
	goCache      workspace.GoCache
	goCacheCalls []goCacheCall
	// lastDir is the workspace root of the latest checkout.
	lastDir string
}

func (w *fakeWorkspaces) Checkout(_ context.Context, _ string, _ int, _ string) (Checkout, error) {
	if w.err != nil {
		return nil, w.err
	}
	dir := w.t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "repo"), 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.lastDir = dir
	return &fakeCheckout{dir: dir, closed: &w.closed, base: w.base, baseAsked: &w.baseAsked,
		extract: w.extract, extractErr: w.extractErr, extracted: &w.extracted,
		modified: w.modified, modifiedErr: w.modifiedErr,
		goCache: w.goCache, goCacheCalls: &w.goCacheCalls,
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

const satisfiedFocusedTestsProof = `{"requirement":"focused-tests","status":"satisfied","evidence":"go test ./... passed"}`

func report(findings string) []byte {
	return []byte(`{"verdict":"Reviewed.","proof_tier":"unit","summary":["scope clean"],"proof":[` + satisfiedFocusedTestsProof + `],"not_checked":[],"findings":[` + findings + `]}`)
}

const goodFinding = `{"severity":"P1","confidence":"high","class":"false-green-proof","title":"Asserts nothing",
 "file":"a.go","line":2,"quote":"var added = 2","contract":"must assert","verification":"read a_test.go","fix":"assert"}`

func setup(t *testing.T, eng *recordingEngine) (*Reviewer, *fakeGitHub, *fakeWorkspaces) {
	t.Helper()
	gh := &fakeGitHub{diff: sampleDiff, files: []github.File{{Filename: "a.go"}}, headSHA: head}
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
