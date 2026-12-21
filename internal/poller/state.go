package poller

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/linuxdynasty/reviewd/internal/github"
)

// inFlightReview tracks one actively running review so a repush of the same
// pull request can cancel it cleanly without penalizing the superseded head.
type inFlightReview struct {
	repoKey    string
	prNumber   int
	headSHA    string
	cancel     context.CancelFunc
	superseded atomic.Bool
}

func (e *inFlightReview) isSuperseded() bool {
	return e != nil && e.superseded.Load()
}

func headKey(repo string, pr github.PullRequest) string {
	return strings.ToLower(repo) + "#" + strconv.Itoa(pr.Number) + "@" + pr.HeadSHA
}

func (p *Poller) maxAttempts() int {
	if p.MaxAttempts < 1 {
		return DefaultMaxAttempts
	}
	return p.MaxAttempts
}

func (p *Poller) failureCount(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failures[key]
}

func (p *Poller) noteFailure(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failures == nil {
		p.failures = map[string]int{}
	}
	p.failures[key]++
	return p.failures[key]
}

func (p *Poller) isInFlight(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.isInFlightLocked(key)
}

func (p *Poller) isInFlightLocked(key string) bool {
	_, ok := p.inFlight[key]
	return ok
}

func (p *Poller) markInFlight(key, repo string, prNumber int, headSHA string, cancel context.CancelFunc) *inFlightReview {
	entry := &inFlightReview{
		repoKey:  strings.ToLower(repo),
		prNumber: prNumber,
		headSHA:  headSHA,
		cancel:   cancel,
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inFlight == nil {
		p.inFlight = map[string]*inFlightReview{}
	}
	p.inFlight[key] = entry
	return entry
}

// cancelSuperseded cancels any in-flight review for a pull request in repo
// whose open head SHA has moved on, freeing its concurrency slot without
// waiting for the stale review to finish. It returns the set of superseded
// head keys so the caller can skip stale pagination duplicates in the same
// cycle even if the cancelled review exits before dispatch visits them. A
// repository that failed to list is not passed here, and closed or missing PRs
// are left alone.
func (p *Poller) cancelSuperseded(repo string, prs []github.PullRequest) map[string]bool {
	if len(prs) == 0 {
		return nil
	}
	type pendingCancel struct {
		pr     int
		oldSHA string
		newSHA string
		cancel context.CancelFunc
	}
	repoKey := strings.ToLower(repo)
	var toCancel []pendingCancel
	var superseded map[string]bool

	p.mu.Lock()
	for k, entry := range p.inFlight {
		if entry.repoKey != repoKey {
			continue
		}
		for _, pr := range prs {
			if pr.Number != entry.prNumber || pr.HeadSHA == "" || pr.HeadSHA == entry.headSHA {
				continue
			}
			// A stale pagination duplicate of an already-superseded in-flight
			// head must not cancel the newer active review for the same PR.
			if other := p.inFlight[headKey(repo, pr)]; other.isSuperseded() {
				continue
			}
			if superseded == nil {
				superseded = map[string]bool{}
			}
			superseded[k] = true
			if entry.superseded.CompareAndSwap(false, true) {
				toCancel = append(toCancel, pendingCancel{
					pr:     entry.prNumber,
					oldSHA: entry.headSHA,
					newSHA: pr.HeadSHA,
					cancel: entry.cancel,
				})
			}
			break
		}
	}
	p.mu.Unlock()

	for _, c := range toCancel {
		p.log().Info("cancelling superseded in-flight review",
			"repo", repo, "pr", c.pr, "old_sha", c.oldSHA, "new_sha", c.newSHA)
		c.cancel()
	}
	return superseded
}

// InFlightCount returns the number of reviews currently in flight.
func (p *Poller) InFlightCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.inFlight)
}

// forgetUnseen drops per-head state for heads that are no longer open (closed,
// or replaced by a new push) or whose repository is no longer polled, which
// bounds the maps. It is only called after a
// cycle that listed every repository, so an outage cannot erase the memory, and
// it never evicts any head that currently has a review in flight.
func (p *Poller) forgetUnseen(seen map[string]bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k := range p.failures {
		if !seen[k] && !p.isInFlightLocked(k) {
			delete(p.failures, k)
		}
	}
	for k := range p.firstPending {
		if !seen[k] && !p.isInFlightLocked(k) {
			delete(p.firstPending, k)
		}
	}
	for k := range p.readySince {
		if !seen[k] {
			p.dropReadyLocked(k)
		}
	}
	for k := range p.lastStatus {
		if !seen[k] && !p.isInFlightLocked(k) {
			delete(p.lastStatus, k)
		}
	}
	for k := range p.memApprovedHeads {
		if !seen[k] && !p.isInFlightLocked(k) {
			delete(p.memApprovedHeads, k)
		}
	}
	for k := range p.proofCache {
		if !seen[k] && !p.isInFlightLocked(k) {
			delete(p.proofCache, k)
		}
	}
	for k := range p.lastRetriggerCheck {
		if !seen[k] && !p.isInFlightLocked(k) {
			delete(p.lastRetriggerCheck, k)
		}
	}
	for k := range p.retriggerAttemptID {
		if !seen[k] && !p.isInFlightLocked(k) {
			delete(p.retriggerAttemptID, k)
		}
	}
}
