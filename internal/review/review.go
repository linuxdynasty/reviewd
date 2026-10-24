// Package review runs one review end to end: check out the pull request head,
// collect the packet, build the prompt, run the engine, validate what it
// returns, and post the result. It implements poller.Reviewer.
//
// Nothing is posted unless every earlier step succeeded, so a failure leaves no
// partial review and the poller retries the head on its next cycle.
package review

import (
	"context"
	"log/slog"
	"path/filepath"
	"strconv"
	"time"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/findings"
	"github.com/linuxdynasty/reviewd/internal/packet"
	"github.com/linuxdynasty/reviewd/internal/poller"
	"github.com/linuxdynasty/reviewd/internal/poster"
	"github.com/linuxdynasty/reviewd/internal/prompt"
	"github.com/linuxdynasty/reviewd/internal/workspace"
)

// ruleFiles are read from the base commit and handed to the engine as the
// repository's own rules, in this order.
var ruleFiles = []string{"AGENTS.md", "CLAUDE.md", "CONTRIBUTING.md", ".reviewd.md"}

// skillPaths are copied from the base commit into the workspace root so the
// engine can load the repository's own rules and skills from there.
var skillPaths = []string{"AGENTS.md", "CLAUDE.md", ".agents", ".claude"}

// GitHub is everything the review needs from GitHub.
type GitHub interface {
	packet.Source
	poster.Client
}

// Checkout is a pull request head checked out for one review.
type Checkout interface {
	// WorkspaceDir is the engine's workspace root; the repository is in its
	// repo/ subdirectory and the packet goes in packet/.
	WorkspaceDir() string
	findings.Source
	ReadBase(ctx context.Context, baseSHA string, paths []string) (map[string]string, error)
	// ExtractBase copies paths from the base commit into the workspace root and
	// returns those that existed there.
	ExtractBase(ctx context.Context, baseSHA string, paths []string) ([]string, error)
	Close()
}

// Checkouts prepares checkouts.
type Checkouts interface {
	Checkout(ctx context.Context, repo string, pr int, sha string) (Checkout, error)
}

// Workspaces adapts a workspace.Manager to Checkouts.
type Workspaces struct{ M *workspace.Manager }

// Checkout implements Checkouts.
func (w Workspaces) Checkout(ctx context.Context, repo string, pr int, sha string) (Checkout, error) {
	c, err := w.M.Checkout(ctx, repo, pr, sha)
	if err != nil {
		return nil, err
	}
	return wsCheckout{c}, nil
}

type wsCheckout struct{ *workspace.Checkout }

func (c wsCheckout) WorkspaceDir() string { return c.Dir }

// Reviewer reviews pull requests.
type Reviewer struct {
	GitHub     GitHub
	Workspaces Checkouts
	// Engines returns the engine called name.
	Engines func(name string) (engine.Engine, error)
	// Self is the login reviewd posts as, used to recognize its earlier reviews.
	Self string
	// Timeout bounds one engine run.
	Timeout time.Duration
	// LoadRepoSkills copies the base branch's rules and skills into the
	// workspace root and has the engine load them.
	LoadRepoSkills bool
	// Log receives the full verdict of each review. Nil uses slog.Default.
	Log *slog.Logger
}

// Review implements poller.Reviewer.
func (r *Reviewer) Review(ctx context.Context, job poller.Job) (poller.Result, error) {
	eng, err := r.Engines(job.Engine)
	if err != nil {
		return poller.Result{}, err
	}
	pr := job.PR
	co, err := r.Workspaces.Checkout(ctx, job.Repo, pr.Number, pr.HeadSHA)
	if err != nil {
		return poller.Result{}, err
	}
	defer co.Close()

	pk, err := packet.Build(ctx, r.GitHub, job.Repo, pr.Number, pr.HeadSHA, r.Self, filepath.Join(co.WorkspaceDir(), "packet"))
	if err != nil {
		return poller.Result{}, err
	}
	rules, err := co.ReadBase(ctx, pk.Pull.BaseSHA, ruleFiles)
	if err != nil {
		return poller.Result{}, err
	}
	var ruleList []prompt.Rule
	for _, p := range ruleFiles {
		if body, ok := rules[p]; ok {
			ruleList = append(ruleList, prompt.Rule{Path: p, Body: body})
		}
	}
	text, err := prompt.Build(prompt.Inputs{Repo: job.Repo, PR: pr.Number, HeadSHA: pr.HeadSHA, Repush: job.Repush, Rules: ruleList})
	if err != nil {
		return poller.Result{}, err
	}

	trust := false
	var notes []string
	if r.LoadRepoSkills {
		copied, err := co.ExtractBase(ctx, pk.Pull.BaseSHA, skillPaths)
		switch {
		case err != nil:
			r.log().Warn("repository skills not loaded", "repo", job.Repo, "pr", pr.Number, "error", err)
			notes = append(notes, "The repository's own rules and skills could not be loaded for this review, so repository-specific checks may be missing.")
		default:
			trust = len(copied) > 0
		}
	}

	ectx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	raw, err := eng.Review(ectx, engine.Request{Workspace: co.WorkspaceDir(), Prompt: text, Model: job.Model, TrustWorkspace: trust})
	if err != nil {
		return poller.Result{}, err
	}
	rep, err := findings.Parse(raw)
	if err != nil {
		return poller.Result{}, err
	}
	rep.NotChecked = append(rep.NotChecked, notes...)
	if pk.DiffTruncated {
		rep.NotChecked = append(rep.NotChecked, "Part of the diff was not shown to the reviewer; changes beyond what it saw were not reviewed.")
	}
	checked := findings.Check(rep, findings.ParseDiff(pk.Diff), co)

	res, err := poster.Post(ctx, r.GitHub, job.Repo, pk.Pull.PullRequest, rep, checked)
	if err != nil {
		return poller.Result{}, err
	}
	r.log().Info("review verdict",
		"repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA, "verdict", rep.Verdict, "proof_tier", rep.ProofTier,
		"inline", len(checked.Inline), "body_only", len(checked.BodyOnly), "rejected", len(checked.Rejected),
		"not_checked", len(rep.NotChecked), "diff_truncated", pk.DiffTruncated)
	for _, rej := range checked.Rejected {
		r.log().Warn("finding rejected", "repo", job.Repo, "pr", pr.Number, "severity", rej.Finding.Severity,
			"title", rej.Finding.Title, "reason", rej.Reason)
	}
	if res.ReactionErr != nil {
		r.log().Warn("review posted but the thumbs-up failed", "repo", job.Repo, "pr", pr.Number, "error", res.ReactionErr)
	}
	return poller.Result{ReviewID: strconv.FormatInt(res.ReviewID, 10), P0: res.Counts.P0, P1: res.Counts.P1, P2: res.Counts.P2}, nil
}

func (r *Reviewer) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

var _ poller.Reviewer = (*Reviewer)(nil)
