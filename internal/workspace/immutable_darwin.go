package workspace

import (
	"io/fs"
	"syscall"

	"golang.org/x/sys/unix"
)

// immutableFlags are the user and system immutable and append-only flags that
// stop a file or directory from being changed or removed.
const immutableFlags = unix.UF_IMMUTABLE | unix.UF_APPEND | unix.SF_IMMUTABLE | unix.SF_APPEND

// clearImmutable removes the immutable and append-only flags from path, the
// equivalent of chflags nouchg,noschg. Clearing the system flags needs
// privilege the daemon does not have, so that part fails quietly and the
// removal that follows reports it.
func clearImmutable(path string, info fs.FileInfo) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Flags&immutableFlags == 0 {
		return
	}
	_ = unix.Chflags(path, int(st.Flags&^immutableFlags))
}
