package poller

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

// DefaultPollConcurrency is the default number of repositories whose open pull
// requests are listed concurrently in a polling cycle.
const DefaultPollConcurrency = config.DefaultPollConcurrency

// pollLimit is the effective repository listing concurrency; zero or less uses
// DefaultPollConcurrency.
func (p *Poller) pollLimit() int {
	if p.PollConcurrency < 1 {
		return DefaultPollConcurrency
	}
	return p.PollConcurrency
}

type repoFetch struct {
	attempted bool
	prs       []github.PullRequest
	err       error
}

func isRateLimit(err error) bool {
	var rl *github.RateLimitError
	if errors.As(err, &rl) {
		return true
	}
	_, transient := engine.IsTransient(err)
	return transient
}

func (p *Poller) safeListOpenPRs(ctx context.Context, repo string) (prs []github.PullRequest, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("lister panic: %v", r)
		}
	}()
	return p.Lister.ListOpenPRs(ctx, repo)
}

func (p *Poller) recordRemainingRateLimits(repos []targets.Resolved, results []repoFetch, c *cycle) {
	for i, res := range results {
		if !res.attempted || res.err == nil || !isRateLimit(res.err) {
			continue
		}
		c.update(func(s *Stats) {
			s.Repos++
			s.RepoErrors++
		})
		p.log().Error("list pull requests failed", "repo", repos[i].FullName, "error", res.err)
		p.noteRateLimit(c, res.err)
	}
}

func (p *Poller) pollRepos(ctx context.Context, repos []targets.Resolved, c *cycle, slots chan struct{}, wg *sync.WaitGroup, ar *asyncRun) {
	if len(repos) <= 1 || p.pollLimit() == 1 {
		p.pollReposSerial(ctx, repos, c, slots, wg, ar)
		return
	}
	p.pollReposConcurrent(ctx, repos, c, slots, wg, ar)
}

func (p *Poller) pollReposSerial(ctx context.Context, repos []targets.Resolved, c *cycle, slots chan struct{}, wg *sync.WaitGroup, ar *asyncRun) {
	for _, r := range repos {
		if c.stopping(ctx) {
			break
		}
		c.update(func(s *Stats) { s.Repos++ })
		prs, err := p.safeListOpenPRs(ctx, r.FullName)
		if err != nil {
			c.update(func(s *Stats) { s.RepoErrors++ })
			p.log().Error("list pull requests failed", "repo", r.FullName, "error", err)
			if p.noteRateLimit(c, err) {
				break
			}
			continue
		}
		p.pruneReady(r.FullName, prs)
		superseded := p.cancelSuperseded(r.FullName, prs)
		for _, pr := range prs {
			if c.stopping(ctx) {
				break
			}
			if superseded[headKey(r.FullName, pr)] {
				continue
			}
			p.dispatch(ctx, r, pr, c, slots, wg, ar)
		}
	}
}

func (p *Poller) pollReposConcurrent(ctx context.Context, repos []targets.Resolved, c *cycle, slots chan struct{}, wg *sync.WaitGroup, ar *asyncRun) {
	if c.stopping(ctx) {
		return
	}
	fetchCtx, cancelFetch := context.WithCancel(ctx)
	defer cancelFetch()

	results := make([]repoFetch, len(repos))
	workers := min(p.pollLimit(), len(repos))
	var next atomic.Int64
	var rateLimitAborted atomic.Bool
	var fetchWG sync.WaitGroup
	fetchWG.Add(workers)
	for range workers {
		go func() {
			defer fetchWG.Done()
			for {
				if fetchCtx.Err() != nil || c.stopping(ctx) {
					return
				}
				i := int(next.Add(1) - 1)
				if i >= len(repos) {
					return
				}
				if fetchCtx.Err() != nil || c.stopping(ctx) {
					return
				}
				prs, err := p.safeListOpenPRs(fetchCtx, repos[i].FullName)
				results[i] = repoFetch{attempted: true, prs: prs, err: err}
				if err != nil && isRateLimit(err) {
					rateLimitAborted.Store(true)
					cancelFetch()
					return
				}
			}
		}()
	}
	fetchWG.Wait()

	for i, r := range repos {
		if c.stopping(ctx) {
			p.recordRemainingRateLimits(repos[i:], results[i:], c)
			break
		}
		res := results[i]
		if !res.attempted {
			continue
		}
		if res.err != nil {
			if rateLimitAborted.Load() && ctx.Err() == nil && !isRateLimit(res.err) && errors.Is(res.err, context.Canceled) {
				continue
			}
			c.update(func(s *Stats) {
				s.Repos++
				s.RepoErrors++
			})
			p.log().Error("list pull requests failed", "repo", r.FullName, "error", res.err)
			if p.noteRateLimit(c, res.err) {
				p.recordRemainingRateLimits(repos[i+1:], results[i+1:], c)
				break
			}
			continue
		}
		c.update(func(s *Stats) { s.Repos++ })
		p.pruneReady(r.FullName, res.prs)
		superseded := p.cancelSuperseded(r.FullName, res.prs)
		for _, pr := range res.prs {
			if c.stopping(ctx) {
				break
			}
			if superseded[headKey(r.FullName, pr)] {
				continue
			}
			p.dispatch(ctx, r, pr, c, slots, wg, ar)
		}
	}
}
