package poller

import (
	"context"
	"path"
	"strings"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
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
func (p *Poller) deferForPendingChecks(ctx context.Context, repo string, pr github.PullRequest, key string, c *cycle) bool {
	deferred, _ := p.inspectCheckRuns(ctx, repo, pr, key, c, true)
	return deferred
}

// checkRunsForGate checks CI runs for an external PR in ci_or_comment mode.
// Unlike deferForPendingChecks, when CI is pending with zero completed
// non-ignored runs it does not bypass the gate on timeout.
func (p *Poller) checkRunsForGate(ctx context.Context, repo string, pr github.PullRequest, key string, c *cycle) (deferred bool, completedNonIgnored int) {
	return p.inspectCheckRuns(ctx, repo, pr, key, c, false)
}

func (p *Poller) inspectCheckRuns(ctx context.Context, repo string, pr github.PullRequest, key string, c *cycle, allowTimeoutBypass bool) (deferred bool, completedNonIgnored int) {
	runs, err := p.Checks.ListCheckRuns(ctx, repo, pr.HeadSHA)
	if err != nil {
		p.log().Warn("list check runs failed; deferring review to next cycle",
			"repo", repo, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
		p.noteRateLimit(c, err)
		c.update(func(s *Stats) { s.WaitingForChecks++ })
		return true, 0
	}
	pending := 0
	pendingNames := make([]string, 0, 5)
	for _, run := range runs {
		if p.isIgnoredCheck(run.Name) {
			continue
		}
		if strings.EqualFold(run.Status, "completed") {
			completedNonIgnored++
			continue
		}
		pending++
		if len(pendingNames) < 5 {
			pendingNames = append(pendingNames, run.Name)
		}
	}
	if pending == 0 {
		p.clearPending(key)
		return false, completedNonIgnored
	}
	now := p.now()
	since := p.markPending(key, now)
	waited := now.Sub(since)
	timeout := p.checkWaitTimeout()
	joinedPending := strings.Join(pendingNames, ", ")
	if waited >= timeout && (allowTimeoutBypass || completedNonIgnored > 0) {
		p.log().Warn("CI check wait timeout reached; dispatching review with pending checks",
			"repo", repo, "pr", pr.Number, "sha", pr.HeadSHA,
			"pending_checks", pending, "total_checks", len(runs), "pending_names", joinedPending,
			"waited", waited.Round(time.Second).String())
		return false, completedNonIgnored
	}
	p.publishStatus(ctx, repo, pr.HeadSHA, key, "pending", "waiting for CI checks", "")
	c.update(func(s *Stats) { s.WaitingForChecks++ })
	p.log().Info("waiting for CI checks before review",
		"repo", repo, "pr", pr.Number, "sha", pr.HeadSHA,
		"pending_checks", pending, "total_checks", len(runs), "pending_names", joinedPending,
		"waited", waited.Round(time.Second).String())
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
