package workspace

import (
	"os"
	"path/filepath"
	"strings"
)

// MaxFileBytes is the largest file Lines will read.
const MaxFileBytes = 4 << 20

// Lines returns the lines of a tracked file as checked out, implementing the
// source that finding validation uses to confirm a quote. It serves only
// regular files that resolve to a place inside the checkout: engine output is
// untrusted, and a finding that names a symlink, git metadata, or a path
// outside the repository would otherwise publish a file it must not.
func (c *Checkout) Lines(path string) ([]string, bool) {
	if path == "" || filepath.IsAbs(path) {
		return nil, false
	}
	clean := filepath.Clean(path)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return nil, false
	}
	if first, _, _ := strings.Cut(filepath.ToSlash(clean), "/"); strings.EqualFold(first, ".git") {
		return nil, false
	}
	root, err := filepath.EvalSymlinks(c.RepoDir)
	if err != nil {
		return nil, false
	}
	full, err := filepath.EvalSymlinks(filepath.Join(root, clean))
	if err != nil || !strings.HasPrefix(full, root+string(filepath.Separator)) {
		return nil, false
	}
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxFileBytes {
		return nil, false
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return nil, false
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines, true
}
