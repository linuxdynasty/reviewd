package workspace

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// maxFallbackCopyBytes caps the total regular-file bytes copied when CoW
// cloning is unavailable, so a huge cache degrades instead of exhausting disk.
const maxFallbackCopyBytes int64 = 512 << 20

type dirMtime struct {
	path    string
	modTime time.Time
}

// checkFallbackCopyBudget verifies that the total size of regular files under
// src does not exceed maxBytes, returning early without writing anything to the
// destination if the cap would be exceeded.
func checkFallbackCopyBudget(src string, maxBytes int64) error {
	var total int64
	return filepath.WalkDir(src, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 || d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		total += fi.Size()
		if total > maxBytes {
			return fmt.Errorf("workspace: cache copy exceeded byte limit")
		}
		return nil
	})
}

// copyDirFallback recursively copies regular files and directories from src to
// dst, skipping symlinks and special files, preserving mtimes, and failing if
// total copied bytes exceed maxBytes. On failure it removes any partial dst.
func copyDirFallback(src, dst string, maxBytes int64) error {
	info, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("workspace: clone source: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("workspace: clone source %q is not a directory", src)
	}
	if err := checkFallbackCopyBudget(src, maxBytes); err != nil {
		return err
	}
	var copied int64
	var dirs []dirMtime
	walkErr := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Never follow or recreate symlinks or special files.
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
		n, err := copyRegularFile(p, target, fi.Mode().Perm()|0o600, fi.ModTime(), maxBytes-copied)
		if err != nil {
			return err
		}
		copied += n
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

// copyRegularFile copies a regular file from src to dst, failing if it exceeds
// maxBytes, and preserves modTime on dst.
func copyRegularFile(src, dst string, mode fs.FileMode, modTime time.Time, maxBytes int64) (int64, error) {
	if maxBytes < 0 {
		return 0, fmt.Errorf("workspace: cache copy exceeded byte limit")
	}
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return 0, err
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
	_ = os.Chtimes(dst, modTime, modTime)
	return n, nil
}
