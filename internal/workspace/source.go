package workspace

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// MaxFileBytes is the largest file Lines will read.
const MaxFileBytes = 4 << 20

// lineTimeout bounds the two git calls behind one Lines call.
const lineTimeout = 30 * time.Second

// Lines returns the lines of a file as committed at the reviewed head,
// implementing the source that finding validation uses to confirm a quote. It
// reads the git object database, not the working tree: the engine's shell can
// write repo/, and so can ordinary tooling such as gofmt -w or go generate, so
// the working tree is not evidence of what the commit says.
//
// It serves only regular files. Engine output is untrusted, and a finding that
// names a symlink, a submodule, git metadata, or a path outside the repository
// would otherwise publish a file it must not. A path that is not in the commit,
// such as one the engine planted in the working tree, is refused.
func (c *Checkout) Lines(path string) ([]string, bool) {
	if !relativePath(path) || strings.ContainsFunc(path, unicode.IsControl) {
		return nil, false
	}
	if first, _, _ := strings.Cut(path, "/"); strings.EqualFold(first, ".git") {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), lineTimeout)
	defer cancel()

	// -l adds the blob size, so an oversized file is refused before it is read.
	listing, err := c.m.run(ctx, c.bare, "ls-tree", "-l", "-z", c.sha, "--", path)
	if err != nil {
		return nil, false
	}
	oid, ok := regularBlob(listing, path)
	if !ok {
		return nil, false
	}
	body, err := c.m.run(ctx, c.bare, "cat-file", "blob", oid)
	if err != nil {
		return nil, false
	}
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines, true
}

// regularBlob reads one "git ls-tree -l -z" listing and returns the object id
// when it is exactly path as a regular file (mode 100644 or 100755) within the
// size cap. A symlink (120000), submodule (160000), or directory is not.
func regularBlob(listing, path string) (oid string, ok bool) {
	entry, _, _ := strings.Cut(listing, "\x00")
	meta, name, found := strings.Cut(entry, "\t")
	if !found || name != path {
		return "", false
	}
	f := strings.Fields(meta) // mode, type, object, size
	if len(f) != 4 || f[1] != "blob" || (f[0] != "100644" && f[0] != "100755") {
		return "", false
	}
	size, err := strconv.Atoi(f[3])
	if err != nil || size > MaxFileBytes {
		return "", false
	}
	return f[2], true
}
