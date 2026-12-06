package poller

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

// FileLister lists the changed files of a pull request. *github.Client
// implements it.
type FileLister interface {
	ListFiles(ctx context.Context, repo string, number int) ([]github.File, error)
}

// RepoFileReader reads a regular file from a repository at a specific commit.
// *github.Client implements it.
type RepoFileReader interface {
	ReadRepoFile(ctx context.Context, repo, ref, path string, maxBytes int64) ([]byte, bool, error)
}

const maxRepoProofCacheEntries = 512

type cachedProof struct {
	baseSHA     string
	baseTrusted bool
	reqs        []proofreq.Requirement
}

type cachedRepoRules struct {
	rules    []proofreq.Custom
	lastUsed time.Time
}

// proofRequirementsForPR computes and caches the proof requirements for pr
// under key. When ok is false, a transient error occurred (already logged,
// rate-limit noted, and WaitingForChecks incremented) and the caller must fail
// closed without burning attempts.
func (p *Poller) proofRequirementsForPR(ctx context.Context, r targets.Resolved, pr github.PullRequest, key string, c *cycle) (reqs []proofreq.Requirement, ok bool) {
	baseTrusted := pr.BaseRef != "" && pr.DefaultBranch != "" && pr.BaseRef == pr.DefaultBranch
	if cached, hit := p.lookupProofCache(key, pr.BaseSHA, baseTrusted); hit {
		return cached, true
	}

	files, err := p.Files.ListFiles(ctx, r.FullName, pr.Number)
	if err != nil {
		p.log().Warn("list PR files failed during proof wait; deferring review to next cycle",
			"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
		p.noteRateLimit(c, err)
		c.update(func(s *Stats) { s.WaitingForChecks++ })
		return nil, false
	}

	headPaths := make([]string, len(files))
	var prevPaths []string
	for i, f := range files {
		headPaths[i] = f.Filename
		if f.PreviousFilename != "" {
			prevPaths = append(prevPaths, f.PreviousFilename)
		}
	}

	var repoRules []proofreq.Custom
	if p.RepoProof != nil && baseTrusted && pr.BaseSHA != "" {
		repoRules, ok = p.repoProofRules(ctx, r.FullName, pr, c)
		if !ok {
			return nil, false
		}
	}

	opRules, err := proofreq.Compile(r.ProofRules, proofreq.SourceOperator)
	if err != nil {
		p.log().Error("compile operator proof rules failed during proof wait; deferring review to next cycle",
			"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
		c.update(func(s *Stats) { s.WaitingForChecks++ })
		return nil, false
	}
	merged, _ := proofreq.Merge(repoRules, opRules)
	change, err := proofreq.ForChange(ctx, headPaths, prevPaths, merged)
	if err != nil {
		p.log().Warn("compute proof requirements failed during proof wait; deferring review to next cycle",
			"repo", r.FullName, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
		c.update(func(s *Stats) { s.WaitingForChecks++ })
		return nil, false
	}

	p.storeProofCache(key, pr.BaseSHA, baseTrusted, change.Requirements)
	return change.Requirements, true
}

func (p *Poller) repoProofRules(ctx context.Context, repo string, pr github.PullRequest, c *cycle) (rules []proofreq.Custom, ok bool) {
	cacheKey := strings.ToLower(repo) + "@" + pr.BaseSHA
	if cached, hit := p.lookupRepoProofCache(cacheKey); hit {
		return cached, true
	}

	body, found, err := p.RepoProof.ReadRepoFile(ctx, repo, pr.BaseSHA, proofreq.RepoFile, proofreq.MaxRepoFileBytes)
	switch {
	case errors.Is(err, github.ErrUnusableRepoFile):
		p.log().Warn("repository proof config unusable during proof wait; using built-in and operator rules",
			"repo", repo, "pr", pr.Number, "base_sha", pr.BaseSHA, "file", proofreq.RepoFile, "error", err)
		p.storeRepoProofCache(cacheKey, nil)
		return nil, true
	case err != nil:
		p.log().Warn("read repository proof config failed during proof wait; deferring review to next cycle",
			"repo", repo, "pr", pr.Number, "base_sha", pr.BaseSHA, "file", proofreq.RepoFile, "error", err)
		p.noteRateLimit(c, err)
		c.update(func(s *Stats) { s.WaitingForChecks++ })
		return nil, false
	case !found:
		p.storeRepoProofCache(cacheKey, nil)
		return nil, true
	}

	parsed, err := proofreq.ParseRepoFile(body)
	if err != nil {
		p.log().Warn("repository proof config rejected during proof wait; using built-in and operator rules",
			"repo", repo, "pr", pr.Number, "base_sha", pr.BaseSHA, "file", proofreq.RepoFile, "error", err)
		p.storeRepoProofCache(cacheKey, nil)
		return nil, true
	}
	p.storeRepoProofCache(cacheKey, parsed)
	return parsed, true
}

func (p *Poller) lookupProofCache(key, baseSHA string, baseTrusted bool) ([]proofreq.Requirement, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.proofCache[key]
	if !ok || entry.baseSHA != baseSHA || entry.baseTrusted != baseTrusted {
		return nil, false
	}
	return slices.Clone(entry.reqs), true
}

func (p *Poller) storeProofCache(key, baseSHA string, baseTrusted bool, reqs []proofreq.Requirement) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.proofCache == nil {
		p.proofCache = map[string]cachedProof{}
	}
	p.proofCache[key] = cachedProof{
		baseSHA:     baseSHA,
		baseTrusted: baseTrusted,
		reqs:        slices.Clone(reqs),
	}
}

func (p *Poller) lookupRepoProofCache(cacheKey string) ([]proofreq.Custom, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.repoProofCache[cacheKey]
	if !ok {
		return nil, false
	}
	entry.lastUsed = p.now()
	p.repoProofCache[cacheKey] = entry
	return slices.Clone(entry.rules), true
}

func (p *Poller) storeRepoProofCache(cacheKey string, rules []proofreq.Custom) {
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.repoProofCache == nil {
		p.repoProofCache = map[string]cachedRepoRules{}
	}
	if _, exists := p.repoProofCache[cacheKey]; !exists && len(p.repoProofCache) >= maxRepoProofCacheEntries {
		var oldestKey string
		var oldestTime time.Time
		first := true
		for k, v := range p.repoProofCache {
			if first || v.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.lastUsed
				first = false
			}
		}
		if !first {
			delete(p.repoProofCache, oldestKey)
		}
	}
	p.repoProofCache[cacheKey] = cachedRepoRules{
		rules:    slices.Clone(rules),
		lastUsed: now,
	}
}

func (p *Poller) markFilesWarned(repo string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.filesWarned == nil {
		p.filesWarned = map[string]bool{}
	}
	k := strings.ToLower(repo)
	if p.filesWarned[k] {
		return false
	}
	p.filesWarned[k] = true
	return true
}
