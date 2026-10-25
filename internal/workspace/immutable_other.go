//go:build !darwin

package workspace

import "io/fs"

// clearImmutable does nothing off macOS. On Linux the immutable attribute can
// be set only with CAP_LINUX_IMMUTABLE, which the sandboxed shell never has, so
// permissions are the only obstacle and makeRemovable has already handled them.
func clearImmutable(string, fs.FileInfo) {}
