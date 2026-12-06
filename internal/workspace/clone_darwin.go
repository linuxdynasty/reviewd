//go:build darwin

package workspace

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// cloneDir clones directory src to non-existent dst using APFS copy-on-write
// clonefile(2), falling back to a bounded regular-file copy when clonefile is
// unsupported (for example across filesystems).
func cloneDir(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("workspace: clone source: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("workspace: clone source %q is not a directory", src)
	}
	if err := unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW); err == nil {
		return nil
	}
	_ = removeTree(dst)
	return copyDirFallback(src, dst, maxFallbackCopyBytes)
}
