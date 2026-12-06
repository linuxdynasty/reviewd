package github

import (
	"strings"
	"sync"
)

const defaultOpenPRCacheEntries = 2048

type prETagEntry struct {
	etag string
	prs  []PullRequest
	seq  uint64
}

// prETagCache stores single-page open-PR responses keyed by API base URL and
// case-insensitive repository full name so repeated ListOpenPRs polls can send
// If-None-Match and avoid re-parsing unchanged lists on 304 Not Modified.
type prETagCache struct {
	mu         sync.Mutex
	maxEntries int
	seq        uint64
	entries    map[string]prETagEntry
}

func prCacheKey(baseURL, repo string) string {
	return baseURL + "\x00" + strings.ToLower(repo)
}

func clonePRs(src []PullRequest) []PullRequest {
	dst := make([]PullRequest, len(src))
	copy(dst, src)
	return dst
}

func (c *prETagCache) limit() int {
	if c.maxEntries > 0 {
		return c.maxEntries
	}
	return defaultOpenPRCacheEntries
}

func (c *prETagCache) get(baseURL, repo string) (string, []PullRequest, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return "", nil, false
	}
	key := prCacheKey(baseURL, repo)
	entry, ok := c.entries[key]
	if !ok {
		return "", nil, false
	}
	c.seq++
	entry.seq = c.seq
	c.entries[key] = entry
	return entry.etag, clonePRs(entry.prs), true
}

func (c *prETagCache) set(baseURL, repo, etag string, prs []PullRequest) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]prETagEntry)
	}
	key := prCacheKey(baseURL, repo)
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.limit() {
		var evictKey string
		var oldest uint64
		first := true
		for k, v := range c.entries {
			if first || v.seq < oldest {
				evictKey = k
				oldest = v.seq
				first = false
			}
		}
		if !first {
			delete(c.entries, evictKey)
		}
	}
	c.seq++
	c.entries[key] = prETagEntry{
		etag: etag,
		prs:  clonePRs(prs),
		seq:  c.seq,
	}
}

func (c *prETagCache) delete(baseURL, repo string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return
	}
	delete(c.entries, prCacheKey(baseURL, repo))
}

func (c *prETagCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
