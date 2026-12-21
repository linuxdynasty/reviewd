package poller

import (
	"context"
	"path"
	"strings"
	"time"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

// CheckLister lists the CI check runs of a commit. *github.Client implements it.
type CheckLister interface {
	ListCheckRuns(ctx context.Context, repo, sha string) ([]github.CheckRun, error)
}

func (p *Poller) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Poller) checkWaitTimeout() time.Duration {
	if p.WaitForChecksTimeout <= 0 {
		return 30 * time.Minute
	}
	return p.WaitForChecksTimeout
}

// deferForPendingChecks reports whether a review should wait for active CI
// checks on pr.HeadSHA to complete. Repos with zero check runs proceed at once.
func (p *Poller) deferForPendingChecks(ctx context.Context, r targets.Resolved, pr github.PullRequest, key string, c *cycle) bool {
	scope := r.WaitForChecksScope
	if scope == "" {
		scope = config.WaitForChecksScopeAll
	}
	deferred, _ := p.inspectCheckRuns(ctx, r, pr, key, c, true, scope)
	return deferred
}

// checkRunsForGate checks CI runs for an external PR in ci_or_comment mode.
// Unlike deferForPendingChecks, when CI is pending with zero completed
// non-ignored runs it does not bypass the gate on timeout, and it always uses
// the "all" wait scope so untrusted external PRs cannot bypass the gate via
// zero-proof or docs-only scoping.
func (p *Poller) checkRunsForGate(ctx context.Context, r targets.Resolved, pr github.PullRequest, key string, c *cycle) (deferred bool, completedNonIgnored int) {
	return p.inspectCheckRuns(ctx, r, pr, key, c, false, config.WaitForChecksScopeAll)
}

func (p *Poller) inspectCheckRuns(ctx context.Context, r targets.Resolved, pr github.PullRequest, key string, c *cycle, allowTimeoutBypass bool, scope string) (deferred bool, completedNonIgnored int) {
	repo := r.FullName
	runs, err := p.Checks.ListCheckRuns(ctx, repo, pr.HeadSHA)
	if err != nil {
		p.log().Warn("list check runs failed; deferring review to next cycle",
			"repo", repo, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
		p.noteRateLimit(c, err)
		c.update(func(s *Stats) { s.WaitingForChecks++ })
		return true, 0
	}
	var pendingRuns []github.CheckRun
	var completedRuns []github.CheckRun
	for _, run := range runs {
		if p.isIgnoredCheck(run.Name) {
			continue
		}
		if strings.EqualFold(run.Status, "completed") {
			completedNonIgnored++
			completedRuns = append(completedRuns, run)
			continue
		}
		pendingRuns = append(pendingRuns, run)
	}
	if len(pendingRuns) == 0 {
		p.clearPending(key)
		return false, completedNonIgnored
	}
	activeScope := config.WaitForChecksScopeAll
	waitRuns := pendingRuns
	unscopedPending := 0
	awaitingProofFanout := false
	var proofIDs []string
	if scope == config.WaitForChecksScopeProof {
		if p.Files == nil {
			if p.markFilesWarned(repo) {
				p.log().Warn("wait_for_checks_scope=proof requires file listing; falling back to all checks",
					"repo", repo)
			}
		} else {
			reqs, ok := p.proofRequirementsForPR(ctx, r, pr, key, c)
			if !ok {
				return true, completedNonIgnored
			}
			activeScope = config.WaitForChecksScopeProof
			proofIDs = proofreq.IDs(reqs)
			waitRuns = nil
			for _, run := range pendingRuns {
				if proofreq.MatchesAnyCheck(reqs, run.Name) {
					waitRuns = append(waitRuns, run)
				} else {
					unscopedPending++
				}
			}
			if len(waitRuns) == 0 {
				if hasCheckEvidencedProof(reqs) && !anyCheckMatchesProof(reqs, completedRuns) {
					// Upstream planner or change-detection jobs (for example
					// pr-plan or Detect code changes) run before downstream
					// proof jobs are created; wait for them to fan out rather
					// than dispatching before proof checks exist.
					for _, run := range pendingRuns {
						if isPlannerCheck(run.Name) {
							waitRuns = append(waitRuns, run)
						}
					}
					if len(waitRuns) > 0 {
						unscopedPending = len(pendingRuns) - len(waitRuns)
						awaitingProofFanout = true
					}
				}
				if len(waitRuns) == 0 {
					p.clearPending(key)
					p.log().Info("skipping unrelated pending CI checks in proof wait scope",
						"repo", repo, "pr", pr.Number, "sha", pr.HeadSHA,
						"wait_scope", activeScope,
						"proof_requirements", strings.Join(proofIDs, ","),
						"unscoped_pending", unscopedPending,
						"total_checks", len(runs))
					return false, completedNonIgnored
				}
			}
		}
	}
	pending := len(waitRuns)
	pendingNames := make([]string, 0, min(pending, 5))
	for _, run := range waitRuns {
		if len(pendingNames) < 5 {
			pendingNames = append(pendingNames, run.Name)
		}
	}
	now := p.now()
	since := p.markPending(key, now)
	waited := now.Sub(since)
	timeout := p.checkWaitTimeout()
	joinedPending := strings.Join(pendingNames, ", ")
	if waited >= timeout && (allowTimeoutBypass || completedNonIgnored > 0) {
		if activeScope == config.WaitForChecksScopeProof {
			p.log().Warn("CI check wait timeout reached; dispatching review with pending checks",
				"repo", repo, "pr", pr.Number, "sha", pr.HeadSHA,
				"wait_scope", activeScope,
				"proof_requirements", strings.Join(proofIDs, ","),
				"pending_checks", pending, "unscoped_pending", unscopedPending,
				"total_checks", len(runs), "pending_names", joinedPending,
				"waited", waited.Round(time.Second).String())
		} else {
			p.log().Warn("CI check wait timeout reached; dispatching review with pending checks",
				"repo", repo, "pr", pr.Number, "sha", pr.HeadSHA,
				"pending_checks", pending, "total_checks", len(runs), "pending_names", joinedPending,
				"waited", waited.Round(time.Second).String())
		}
		return false, completedNonIgnored
	}
	statusDesc := "waiting for CI checks"
	if activeScope == config.WaitForChecksScopeProof {
		statusDesc = "waiting for proof CI checks"
	}
	p.publishStatus(ctx, repo, pr.HeadSHA, key, "pending", statusDesc, "")
	c.update(func(s *Stats) { s.WaitingForChecks++ })
	if activeScope == config.WaitForChecksScopeProof {
		p.log().Info("waiting for proof CI checks before review",
			"repo", repo, "pr", pr.Number, "sha", pr.HeadSHA,
			"wait_scope", activeScope,
			"awaiting_proof_checks", awaitingProofFanout,
			"proof_requirements", strings.Join(proofIDs, ","),
			"pending_checks", pending, "unscoped_pending", unscopedPending,
			"total_checks", len(runs), "pending_names", joinedPending,
			"waited", waited.Round(time.Second).String())
	} else {
		p.log().Info("waiting for CI checks before review",
			"repo", repo, "pr", pr.Number, "sha", pr.HeadSHA,
			"pending_checks", pending, "total_checks", len(runs), "pending_names", joinedPending,
			"waited", waited.Round(time.Second).String())
	}
	return true, completedNonIgnored
}

func (p *Poller) isIgnoredCheck(name string) bool {
	if len(p.WaitForChecksIgnore) == 0 {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(name))
	for _, pat := range p.WaitForChecksIgnore {
		pat = strings.ToLower(strings.TrimSpace(pat))
		if pat == "" {
			continue
		}
		if matchCheckPattern(low, pat) {
			return true
		}
	}
	return false
}

// matchCheckPattern matches a lowercased check-run name against a lowercased
// ignore pattern using exact match, any " / " job suffix (for reusable workflow
// check names like "workflow / job"), or an explicit path.Match glob when pat
// contains *, ?, or [.
func matchCheckPattern(name, pat string) bool {
	hasGlob := strings.ContainsAny(pat, "*?[")
	match := func(candidate string) bool {
		if candidate == pat {
			return true
		}
		if hasGlob {
			ok, err := path.Match(pat, candidate)
			return err == nil && ok
		}
		return false
	}
	if match(name) {
		return true
	}
	for rest := name; ; {
		_, after, ok := strings.Cut(rest, " / ")
		if !ok {
			return false
		}
		if match(after) {
			return true
		}
		rest = after
	}
}

func (p *Poller) markPending(key string, now time.Time) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.firstPending == nil {
		p.firstPending = map[string]time.Time{}
	}
	if t, ok := p.firstPending[key]; ok {
		return t
	}
	p.firstPending[key] = now
	return now
}

func (p *Poller) clearPending(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.firstPending, key)
}

func hasCheckEvidencedProof(reqs []proofreq.Requirement) bool {
	for _, r := range reqs {
		if len(r.CheckPatterns) > 0 {
			return true
		}
	}
	return false
}

func anyCheckMatchesProof(reqs []proofreq.Requirement, runs []github.CheckRun) bool {
	for _, run := range runs {
		if proofreq.MatchesAnyCheckWord(reqs, run.Name) {
			return true
		}
	}
	return false
}

// plannerCheckWords are whole-word tokens identifying upstream workflow
// planner or change-detection jobs that fan out downstream proof checks.
var plannerCheckWords = map[string]bool{
	"plan":      true,
	"change":    true,
	"changed":   true,
	"changes":   true,
	"detect":    true,
	"detection": true,
	"filter":    true,
	"matrix":    true,
	"selective": true,
	"setup":     true,
	"prepare":   true,
	"fanout":    true,
	"discover":  true,
}

func isPlannerCheck(name string) bool {
	for _, tok := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) {
		if plannerCheckWords[tok] {
			return true
		}
	}
	return false
}
