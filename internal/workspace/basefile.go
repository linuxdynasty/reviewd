package workspace

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrUnusableBaseFile means a path exists at the base commit but cannot be
// used as a config file: it is a symlink, a submodule, a directory, or larger
// than allowed. It is the base's own content at fault, so retrying cannot
// help; the caller should say so rather than treat the file as absent.
var ErrUnusableBaseFile = errors.New("unusable base file")

// ReadBaseFile returns the content of one regular file as it is at the base
// commit, read from git's object store and never from the pull request's
// checkout on disk. found is false when the base has no entry at p. A
// symlink, submodule, directory, or file over limit bytes is an error wrapping
// ErrUnusableBaseFile, so it is visible instead of passing for absent.
func (c *Checkout) ReadBaseFile(ctx context.Context, baseSHA, p string, limit int64) (body string, found bool, err error) {
	if !commit.MatchString(baseSHA) {
		return "", false, fmt.Errorf("workspace: %q is not a full commit id", baseSHA)
	}
	if !relativePath(p) {
		return "", false, fmt.Errorf("workspace: %q is not a relative path inside the repository", p)
	}
	mu := c.m.lock(c.repo)
	mu.Lock()
	defer mu.Unlock()
	if err := c.fetchBase(ctx, baseSHA); err != nil {
		return "", false, err
	}
	listing, err := c.m.run(ctx, c.bare, "--literal-pathspecs", "ls-tree", "-z", "-l", baseSHA, "--", p)
	if err != nil {
		return "", false, err
	}
	// -z keeps a path with unusual characters unquoted, so it compares as is.
	for _, line := range strings.Split(listing, "\x00") {
		// "<mode> <type> <object> <size>\t<path>"
		meta, name, ok := strings.Cut(line, "\t")
		if !ok || name != p {
			continue
		}
		f := strings.Fields(meta)
		if len(f) < 4 {
			return "", false, fmt.Errorf("workspace: unexpected ls-tree output for %q", p)
		}
		mode, object := f[0], f[2]
		if mode != "100644" && mode != "100755" {
			return "", false, fmt.Errorf("workspace: %s at the base is %s, not a regular file: %w", p, entryKind(mode), ErrUnusableBaseFile)
		}
		size, err := strconv.ParseInt(f[3], 10, 64)
		if err != nil {
			return "", false, fmt.Errorf("workspace: size of %q: %w", p, err)
		}
		if size > limit {
			return "", false, fmt.Errorf("workspace: %s at the base is %d bytes, more than the %d allowed: %w", p, size, limit, ErrUnusableBaseFile)
		}
		body, err := c.m.run(ctx, c.bare, "cat-file", "blob", object)
		if err != nil {
			return "", false, err
		}
		if int64(len(body)) > limit {
			return "", false, fmt.Errorf("workspace: %s at the base is more than the %d bytes allowed: %w", p, limit, ErrUnusableBaseFile)
		}
		return body, true, nil
	}
	return "", false, nil
}

func entryKind(mode string) string {
	switch mode {
	case "120000":
		return "a symlink"
	case "160000":
		return "a submodule"
	case "040000":
		return "a directory"
	}
	return "mode " + mode
}
