package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// modifiedTimeout bounds the status call that reports what the engine changed.
const modifiedTimeout = 30 * time.Second

// worktreeGitDir returns the administrative directory git keeps for the linked
// worktree at repoDir, by reading the "gitdir:" pointer in repoDir/.git. Call it
// right after the worktree is created: the engine's shell can later rewrite that
// file, and a status taken through a repointed .git would answer for some other
// repository.
func worktreeGitDir(repoDir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(repoDir, ".git"))
	if err != nil {
		return "", err
	}
	dir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok || strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("unexpected .git file %q", strings.TrimSpace(string(b)))
	}
	return strings.TrimSpace(dir), nil
}

// Modified reports the paths in the working tree that differ from the reviewed
// commit: edited or deleted tracked files and untracked files. Call it after the
// engine returns. Findings are checked against the commit, not the working tree,
// so a rewrite never changes what is accepted, but it is worth telling the
// operator about: honest tooling does it (gofmt -w, go generate, a lockfile
// update) and so does a hostile pull request. Files git ignores are not listed.
func (c *Checkout) Modified(ctx context.Context) ([]string, error) {
	// The sandboxed shell can write anywhere in the working tree, so git must
	// not look inside a nested repository it plants at a gitlink: status would
	// run that repository's own configuration (a filter.*.clean command) as the
	// daemon user, outside the sandbox. A gitlink is ignored, and the call is
	// bounded so a pathological tree cannot hang the review.
	ctx, cancel := context.WithTimeout(ctx, modifiedTimeout)
	defer cancel()
	out, err := c.m.run(ctx, c.gitDir, "--work-tree="+c.RepoDir, "status", "--porcelain", "-z", "--ignore-submodules=all")
	if err != nil {
		return nil, err
	}
	var paths []string
	records := strings.Split(out, "\x00")
	for _, r := range records {
		if len(r) < 4 { // "XY path"
			continue
		}
		paths = append(paths, r[3:])
	}
	return paths, nil
}
