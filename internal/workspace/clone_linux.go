//go:build linux

package workspace

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// cloneDir clones directory src to dst using FICLONE reflinks per regular file
// where supported (Btrfs, XFS, etc.), falling back to a bounded byte copy
// otherwise. Symlinks and special files are skipped and mtimes are preserved.
func cloneDir(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("workspace: clone source: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("workspace: clone source %q is not a directory", src)
	}
	var copied int64
	var checkedFallbackBudget bool
	var dirs []dirMtime
	walkErr := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := dst
		if rel != "." {
			target = filepath.Join(dst, rel)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			dirs = append(dirs, dirMtime{path: target, modTime: fi.ModTime()})
			return nil
		}
		n, err := cloneOrCopyFile(src, p, target, fi.Mode().Perm()|0o600, maxFallbackCopyBytes-copied, &checkedFallbackBudget)
		if err != nil {
			return err
		}
		copied += n
		_ = os.Chtimes(target, fi.ModTime(), fi.ModTime())
		return nil
	})
	if walkErr != nil {
		_ = removeTree(dst)
		return walkErr
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Chtimes(dirs[i].path, dirs[i].modTime, dirs[i].modTime)
	}
	return nil
}

// cloneOrCopyFile reflinks srcFile to dst with FICLONE, falling back to a
// bounded copy when the filesystem does not support reflinks. Reflinked files
// count as 0 fallback bytes copied. On the first non-reflink fallback, it
// pre-checks the full source tree size against maxFallbackCopyBytes so an
// oversized cache degrades to cold without copying up to the cap first.
func cloneOrCopyFile(srcRoot, srcFile, dst string, mode fs.FileMode, maxBytes int64, checkedBudget *bool) (int64, error) {
	in, err := os.Open(srcFile)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return 0, err
	}
	if err := unix.IoctlFileClone(int(out.Fd()), int(in.Fd())); err == nil {
		if err := out.Close(); err != nil {
			_ = os.Remove(dst)
			return 0, err
		}
		return 0, nil
	}
	if !*checkedBudget {
		*checkedBudget = true
		if err := checkFallbackCopyBudget(srcRoot, maxFallbackCopyBytes); err != nil {
			_ = out.Close()
			_ = os.Remove(dst)
			return 0, err
		}
	}
	if maxBytes < 0 {
		_ = out.Close()
		_ = os.Remove(dst)
		return 0, fmt.Errorf("workspace: cache copy exceeded byte limit")
	}
	n, copyErr := io.Copy(out, io.LimitReader(in, maxBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return 0, closeErr
	}
	if n > maxBytes {
		_ = os.Remove(dst)
		return 0, fmt.Errorf("workspace: cache copy exceeded byte limit")
	}
	return n, nil
}
