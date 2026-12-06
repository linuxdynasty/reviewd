//go:build !darwin && !linux

package workspace

// cloneDir falls back to a bounded regular-file copy on platforms without CoW
// clone support.
func cloneDir(src, dst string) error {
	return copyDirFallback(src, dst, maxFallbackCopyBytes)
}
