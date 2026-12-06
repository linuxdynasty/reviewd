package poller

import (
	"strconv"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/github"
)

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

func (p *Poller) markInFlight(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inFlight == nil {
		p.inFlight = map[string]struct{}{}
	}
	p.inFlight[key] = struct{}{}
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
}
