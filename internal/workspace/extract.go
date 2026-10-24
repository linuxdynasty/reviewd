package workspace

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	// MaxBaseTreeBytes caps the total size of base files ExtractBase copies.
	MaxBaseTreeBytes = 8 << 20
	maxBaseFiles     = 2000
)

// ExtractBase copies the given files and directories as they are at the base
// commit into the workspace root, beside the checkout. This is how an engine
// can load the repository's own rules and skills while the pull request cannot
// change them: the engine's trusted workspace root holds only base content, and
// the pull request's code stays in repo/.
//
// Only regular files are copied, without execute bits. Symlinks are skipped
// because they can point anywhere on disk. Paths absent from the base are
// skipped. It returns the paths that were present, sorted.
func (c *Checkout) ExtractBase(ctx context.Context, baseSHA string, paths []string) ([]string, error) {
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
	if err := c.fetchBase(ctx, baseSHA); err != nil {
		return nil, err
	}

	var present []string
	var total int64
	for _, p := range paths {
		listing, err := c.m.run(ctx, c.bare, "--literal-pathspecs", "ls-tree", "-r", "-l", baseSHA, "--", p)
		if err != nil {
			return nil, err
		}
		found := false
		for _, line := range strings.Split(strings.TrimSpace(listing), "\n") {
			if line == "" {
				continue
			}
			// "<mode> <type> <sha> <size>\t<path>"; symlinks and submodules carry no content here.
			meta, _, _ := strings.Cut(line, "\t")
			f := strings.Fields(meta)
			if len(f) < 4 || (f[0] != "100644" && f[0] != "100755") {
				continue
			}
			size, _ := strconv.ParseInt(f[3], 10, 64)
			total += size
			found = true
		}
		if found {
			present = append(present, p)
		}
	}
	if total > MaxBaseTreeBytes {
		return nil, fmt.Errorf("workspace: base rules are too large to copy: %d bytes, limit %d", total, MaxBaseTreeBytes)
	}
	if len(present) == 0 {
		return nil, nil
	}

	args := append([]string{"--literal-pathspecs", "archive", "--format=tar", baseSHA, "--"}, present...)
	archive, err := c.m.run(ctx, c.bare, args...)
	if err != nil {
		return nil, err
	}
	if err := c.unpack(strings.NewReader(archive)); err != nil {
		return nil, err
	}
	sort.Strings(present)
	return present, nil
}

// unpack writes regular files and directories from a tar stream into the
// workspace root and ignores everything else.
func (c *Checkout) unpack(r io.Reader) error {
	tr := tar.NewReader(r)
	files := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("workspace: read base archive: %w", err)
		}
		name := filepath.Clean(h.Name)
		if !relativePath(filepath.ToSlash(name)) {
			continue
		}
		dest := filepath.Join(c.Dir, name)
		if !strings.HasPrefix(dest, c.Dir+string(filepath.Separator)) {
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return fmt.Errorf("workspace: %w", err)
			}
		case tar.TypeReg:
			if files++; files > maxBaseFiles {
				return fmt.Errorf("workspace: base rules have more than %d files", maxBaseFiles)
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return fmt.Errorf("workspace: %w", err)
			}
			var buf bytes.Buffer
			if _, err := io.Copy(&buf, io.LimitReader(tr, MaxBaseTreeBytes+1)); err != nil {
				return fmt.Errorf("workspace: read base archive: %w", err)
			}
			if err := os.WriteFile(dest, buf.Bytes(), 0o644); err != nil {
				return fmt.Errorf("workspace: %w", err)
			}
		}
	}
}
