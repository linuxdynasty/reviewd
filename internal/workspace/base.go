package workspace

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// ReadBase returns the contents of paths as they are at the base commit. The
// pull request cannot change them, which is why repository rule files are read
// this way and not from the checkout. Paths missing from the base, and files
// larger than MaxFileBytes, are left out of the result.
func (c *Checkout) ReadBase(ctx context.Context, baseSHA string, paths []string) (map[string]string, error) {
	if !commit.MatchString(baseSHA) {
		return nil, fmt.Errorf("workspace: %q is not a full commit id", baseSHA)
	}
	for _, p := range paths {
		if !relativePath(p) {
			return nil, fmt.Errorf("workspace: %q is not a relative path inside the repository", p)
		}
	}
	mu := c.m.lock(c.repo)
	mu.Lock()
	defer mu.Unlock()

	fctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	if _, err := c.m.run(fctx, c.bare, "fetch", "-q", "--no-tags", "--depth=1", c.url, baseSHA); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, p := range paths {
		obj := baseSHA + ":" + p
		sizeText, err := c.m.run(ctx, c.bare, "cat-file", "-s", obj)
		if err != nil {
			continue // not present at the base
		}
		if size, err := strconv.Atoi(strings.TrimSpace(sizeText)); err != nil || size > MaxFileBytes {
			continue
		}
		body, err := c.m.run(ctx, c.bare, "cat-file", "blob", obj)
		if err != nil {
			continue
		}
		out[p] = body
	}
	return out, nil
}

// relativePath reports whether p is a clean relative slash-separated path.
func relativePath(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\\x00:") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == ".." {
			return false
		}
	}
	return true
}
