// Package review runs one review end to end: check out the pull request head,
// collect the packet, build the prompt, run the engine, validate what it
// returns, and post the result. It implements poller.Reviewer.
//
// Nothing is posted unless every earlier step succeeded, so a failure leaves no
// partial review and the poller retries the head on its next cycle.
package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/findings"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/packet"
	"github.com/linuxdynasty/reviewd/internal/poller"
	"github.com/linuxdynasty/reviewd/internal/poster"
	"github.com/linuxdynasty/reviewd/internal/prompt"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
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
	// DefaultBranch returns the repository's default branch.
	DefaultBranch(ctx context.Context, repo string) (string, error)
}

// Checkout is a pull request head checked out for one review.
type Checkout interface {
	// WorkspaceDir is the engine's workspace root; the repository is in its
	// repo/ subdirectory and the packet goes in packet/.
	WorkspaceDir() string
	// ScratchDir is an empty directory for the engine's build output and
	// caches. It is removed with the checkout.
	ScratchDir() string
	findings.Source
	// Modified lists the paths in the checkout that differ from the reviewed
	// commit. Findings are validated against the commit, so this is a signal for
	// the operator, not an input to validation.
	Modified(ctx context.Context) ([]string, error)
	ReadBase(ctx context.Context, baseSHA string, paths []string) (map[string]string, error)
	// ReadBaseFile reads one regular file from the base commit's objects, not
	// the checkout. A symlink, submodule, or file over limit is an error
	// wrapping workspace.ErrUnusableBaseFile.
	ReadBaseFile(ctx context.Context, baseSHA, path string, limit int64) (body string, found bool, err error)
	// ExtractBase copies paths from the base commit into the workspace root and
	// returns those that existed there.
	ExtractBase(ctx context.Context, baseSHA string, paths []string) ([]string, error)
	// PrepareGoCache warms or attaches per-repository Go caches for baseSHA.
	// When allowWarm is false, it reuses any existing warm cache without
	// running go build or go mod download.
	PrepareGoCache(ctx context.Context, baseSHA string, allowWarm bool) workspace.GoCache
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

func (c wsCheckout) ScratchDir() string { return c.Checkout.ScratchDir }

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
	// RunChecks lets the engine run the change's own tests and build.
	RunChecks bool
	// CheckProcs returns the processor cap for each review's checks right
	// before the engine runs. Nil or a non-positive return value sets no cap.
	CheckProcs func() int
	// SkipIfPosted makes Review return the existing review instead of reviewing
	// again when reviewd already posted one for this head. It covers a review
	// that posted but whose ledger write failed. A dry run leaves it off.
	SkipIfPosted bool
	// Secrets are credentials that must never appear in a posted review.
	Secrets []string
	// SecretsForRepo, if set, returns additional credentials (such as freshly
	// minted GitHub App installation tokens) that must never appear in a posted
	// review or review logs for repo.
	SecretsForRepo func(ctx context.Context, repo string) []string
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
	if r.SkipIfPosted {
		if id, blocking, ok := alreadyPosted(pk.Reviews, r.Self, pr.HeadSHA); ok {
			r.log().Info("this head already has a reviewd review; not reviewing again", "repo", job.Repo, "pr", pr.Number, "review_id", id)
			return poller.Result{ReviewID: id, Blocking: blocking}, nil
		}
	}

	// Rules and skills come from the base commit, which the pull request cannot
	// change. That holds only if the base is the default branch: a pull request
	// stacked on another branch has a base nobody has reviewed.
	defaultBranch, err := r.GitHub.DefaultBranch(ctx, job.Repo)
	if err != nil {
		return poller.Result{}, err
	}
	baseTrusted := pk.Pull.BaseRef == defaultBranch
	var notes []string
	if !baseTrusted {
		notes = append(notes, fmt.Sprintf("The pull request's base branch %q is not the repository's default branch (%q), so its rules and skills were not loaded: that branch's contents have not been reviewed.", pk.Pull.BaseRef, defaultBranch))
	}
	var ruleList []prompt.Rule
	if baseTrusted {
		rules, err := co.ReadBase(ctx, pk.Pull.BaseSHA, ruleFiles)
		if err != nil {
			return poller.Result{}, err
		}
		for _, p := range ruleFiles {
			if body, ok := rules[p]; ok {
				ruleList = append(ruleList, prompt.Rule{Path: p, Body: body})
			}
		}
	}
	proofNotes, err := r.applyProofRules(ctx, co, job, &pk, baseTrusted)
	if err != nil {
		return poller.Result{}, err
	}
	notes = append(notes, proofNotes...)
	// Running the change's code is for branches in the repository itself, which
	// only people with write access can push. A fork can come from anyone.
	runChecks := r.RunChecks && !pk.Pull.FromFork
	if r.RunChecks && pk.Pull.FromFork {
		notes = append(notes, "This pull request comes from a fork, so its code was not run: running a stranger's code is not allowed here, and what the method asks you to run was checked by reading only.")
	}
	text, err := prompt.Build(prompt.Inputs{Repo: job.Repo, PR: pr.Number, HeadSHA: pr.HeadSHA, Repush: job.Repush, Rules: ruleList, RunChecks: runChecks, ScratchDir: co.ScratchDir(),
		Timeout: r.Timeout, SandboxedShell: engine.ShellSandboxed(job.Engine)})
	if err != nil {
		return poller.Result{}, err
	}

	trust := false
	if r.LoadRepoSkills && baseTrusted {
		copied, err := co.ExtractBase(ctx, pk.Pull.BaseSHA, skillPaths)
		switch {
		case err != nil:
			r.log().Warn("repository skills not loaded", "repo", job.Repo, "pr", pr.Number, "error", err)
			notes = append(notes, "The repository's own rules and skills could not be loaded for this review, so repository-specific checks may be missing.")
		default:
			trust = len(copied) > 0
		}
	}

	var goCache workspace.GoCache
	if runChecks {
		goCache = co.PrepareGoCache(ctx, pk.Pull.BaseSHA, baseTrusted)
	}
	procs := 0
	if runChecks && r.CheckProcs != nil {
		procs = max(0, r.CheckProcs())
	}
	ectx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	raw, err := eng.Review(ectx, engine.Request{
		Workspace:      co.WorkspaceDir(),
		Prompt:         text,
		Model:          job.Model,
		TrustWorkspace: trust,
		RunChecks:      runChecks,
		MaxProcs:       procs,
		GoModCache:     goCache.ModCache,
		GoCache:        goCache.BuildCache,
		ProofIDs:       proofreq.IDs(pk.ProofRequirements),
	})
	if err != nil {
		// The engine's error carries the tail of its stderr, which the sandboxed
		// shell can fill with a file it was able to read.
		if poster.LeaksText(err.Error(), r.secrets(ctx, job.Repo)) {
			err = errors.New("engine failed; its message was withheld because it contained a credential")
		}
		return poller.Result{}, err
	}
	r.warnIfModified(ctx, co, job.Repo, pr.Number)
	rep, nReports, err := findings.ParseAll(raw)
	if err != nil {
		return poller.Result{}, r.logUnusableOutput(ctx, job.Repo, pr.Number, raw, err)
	}
	if nReports > 1 {
		// The engine answered, finished a check, and sent a revised report. The
		// last one is its final answer.
		r.log().Info("the engine sent several reports; the last one is used", "repo", job.Repo, "pr", pr.Number, "reports", nReports)
	}
	if pk.DiffTruncated {
		notes = append(notes, "Part of the diff was not shown to the reviewer; changes beyond what it saw were not reviewed.")
	}
	// reviewd's own notes go first: the posted list is capped, so an engine with
	// a long list of its own must not push them out of the review.
	rep.NotChecked = append(notes, rep.NotChecked...)
	checked := findings.CheckWithProof(rep, findings.ParseDiff(pk.Diff), co, proofreq.IDs(pk.ProofRequirements))
	// Retry when the engine omitted a required proof row, the report has no
	// blocking findings (no P0/P1 and no rejected blocking findings), and
	// attempts remain. Reports with P0/P1 or rejected blocking findings post
	// immediately so real defects are never delayed; reports with only P2/P3 or
	// zero findings retry instead of posting a false verdict=blocking purely
	// from a formatting omission. Exhausted final attempts fall through to post
	// a blocking review naming the omitted proof rather than stranding the head
	// with zero posted reviews.
	counts := checked.Counts()
	if len(checked.UnaccountedProof) > 0 && counts.P0+counts.P1 == 0 && checked.RejectedBlocking() == 0 && !job.FinalAttempt {
		omitted := strings.Join(checked.UnaccountedProof, ", ")
		r.log().Warn("engine omitted required proof rows; not posting so poller retries",
			"repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA, "unaccounted_proof", omitted)
		return poller.Result{}, fmt.Errorf("engine omitted required proof row(s): %s", omitted)
	}

	res, err := poster.PostGuarded(ctx, r.GitHub, job.Repo, pk.Pull.PullRequest, rep, checked, r.secrets(ctx, job.Repo))
	if err != nil {
		return poller.Result{}, err
	}
	r.log().Info("review verdict",
		"repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA, "verdict", rep.Verdict, "proof_tier", rep.ProofTier,
		"inline", len(checked.Inline), "body_only", len(checked.BodyOnly), "rejected", len(checked.Rejected),
		"missing_proof", len(checked.MissingProof),
		"not_checked", len(rep.NotChecked), "diff_truncated", pk.DiffTruncated,
		"escape_hatches", pk.EscapeHatches)
	for _, rej := range checked.Rejected {
		// PostGuarded has scanned every field printed here, and refuses to post a
		// review that holds the token, so none of it can.
		r.log().Warn("finding rejected", "repo", job.Repo, "pr", pr.Number, "severity", rej.Finding.Severity,
			"title", rej.Finding.Title, "reason", rej.Reason)
	}
	if res.ReactionErr != nil {
		r.log().Warn("review posted but the thumbs-up failed", "repo", job.Repo, "pr", pr.Number, "error", res.ReactionErr)
	}
	return poller.Result{
		ReviewID:         strconv.FormatInt(res.ReviewID, 10),
		P0:               res.Counts.P0,
		P1:               res.Counts.P1,
		P2:               res.Counts.P2,
		MissingProof:     res.MissingProof,
		RejectedBlocking: res.RejectedBlocking,
		Blocking:         res.Blocking,
		Findings:         ledgerFindings(checked),
	}, nil
}

// withheldText stands in for engine text that held a credential.
const withheldText = "(withheld: it contained a credential)"

// maxLoggedPaths caps how many changed paths one warning names; the count of all
// of them is always logged.
const maxLoggedPaths = 6

// warnIfModified logs when the engine, or a tool it ran, changed the checkout.
// It never fails the review: findings are validated against the reviewed commit
// and not the working tree, and honest tooling (gofmt -w, go generate, a
// lockfile update) rewrites files.
func (r *Reviewer) warnIfModified(ctx context.Context, co Checkout, repo string, pr int) {
	paths, err := co.Modified(ctx)
	if err != nil {
		r.log().Warn("could not check whether the engine changed the checkout", "repo", repo, "pr", pr, "error", err)
		return
	}
	if len(paths) == 0 {
		return
	}
	// A path is engine-controlled: a file named after a credential it read would
	// be logged whole, so such a path is left out and counted instead.
	secrets := r.secrets(ctx, repo)
	var shown []string
	withheld := 0
	for _, p := range paths {
		switch {
		case poster.LeaksText(p, secrets):
			withheld++
		case len(shown) < maxLoggedPaths:
			shown = append(shown, p)
		}
	}
	// Names printed side by side read as one string.
	list := strings.Join(shown, ", ")
	if poster.LeaksTexts(shown, secrets) {
		list, withheld = "", len(paths)
	}
	r.log().Warn("the engine changed the checkout; findings were still validated against the reviewed commit",
		"repo", repo, "pr", pr, "changed", len(paths), "paths", list, "withheld", withheld)
}

// alreadyPosted finds a review by self carrying this head's marker. The marker
// names the head, so a review on any other commit cannot match. It also reports
// whether the previously posted review recorded a blocking verdict.
func alreadyPosted(reviews []github.Review, self, head string) (id string, blocking bool, ok bool) {
	for _, rv := range reviews {
		if strings.EqualFold(rv.Author, self) && strings.Contains(rv.Body, poster.Marker(head)) {
			return strconv.FormatInt(rv.ID, 10), strings.Contains(rv.Body, "<!-- reviewd:verdict=blocking "), true
		}
	}
	return "", false, false
}

func (r *Reviewer) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

func (r *Reviewer) secrets(ctx context.Context, repo string) []string {
	if r.SecretsForRepo == nil {
		return r.Secrets
	}
	extra := r.SecretsForRepo(ctx, repo)
	if len(extra) == 0 {
		return r.Secrets
	}
	if len(r.Secrets) == 0 {
		return extra
	}
	out := make([]string, 0, len(r.Secrets)+len(extra))
	out = append(out, r.Secrets...)
	out = append(out, extra...)
	return out
}

var _ poller.Reviewer = (*Reviewer)(nil)

// excerptBytes bounds each end of the engine output that logUnusableOutput logs.
const excerptBytes = 600

// logUnusableOutput records the start and end of engine output that did not
// parse, and the bytes around where the first JSON value ends. A review can run
// for half an hour and then fail, and the output is gone once the run ends, so
// the error alone cannot say whether the engine added text, repeated the report
// or cut it short. The ends miss text in the middle of a long output, which is
// where a second report or a closing remark would sit.
//
// All of it is engine-controlled: the sandboxed shell can read the token file,
// and the decoder's error repeats the engine's own text, such as the name of an
// unknown field. The excerpts and the error are logged side by side and the
// error is logged again by the caller, so a credential in any of them, or split
// across them in any order, withholds all of them. It returns the error to hand
// back: parseErr, or a fixed message when parseErr carries a credential.
func (r *Reviewer) logUnusableOutput(ctx context.Context, repo string, pr int, raw []byte, parseErr error) error {
	head, tail := raw, []byte(nil)
	if len(raw) > 2*excerptBytes {
		head, tail = raw[:excerptBytes], raw[len(raw)-excerptBytes:]
	}
	secrets := r.secrets(ctx, repo)
	headText, tailText, afterText, errText := string(head), string(tail), afterFirstValue(raw), parseErr.Error()
	errLeaks := poster.LeaksText(errText, secrets)
	if errLeaks {
		parseErr = errors.New("findings: the engine output could not be parsed; the details were withheld because they contained a credential")
		errText = withheldText
	}
	// The cause stays when only an excerpt holds the credential: the operator
	// needs it, and it is the decoder's own text.
	if errLeaks || poster.LeaksTexts([]string{headText, tailText, afterText, errText}, secrets) {
		headText, tailText, afterText = withheldText, withheldText, withheldText
	}
	// The decoder repeats the engine's text, such as a key of any length.
	if len(errText) > excerptBytes {
		errText = boundedText(errText, excerptBytes)
		parseErr = errors.New(errText)
	}
	attrs := []any{"repo", repo, "pr", pr, "error", errText, "output_bytes", len(raw),
		"output_head", headText, "output_tail", tailText}
	if afterText != "" {
		attrs = append(attrs, "output_after_report", afterText)
	}
	r.log().Error("engine output unusable", attrs...)
	return parseErr
}

// boundedText cuts s to at most n bytes without splitting a character and marks the cut.
func boundedText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "... (cut)"
}

// afterFirstValue returns the bytes around the end of the first JSON value in
// raw: a little before it and a bounded amount after. It returns "" when raw
// holds no complete JSON value.
func afterFirstValue(raw []byte) string {
	var first json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(raw))
	if dec.Decode(&first) != nil {
		return ""
	}
	end := int(dec.InputOffset())
	from, to := max(end-100, 0), min(end+excerptBytes, len(raw))
	return string(raw[from:to])
}
