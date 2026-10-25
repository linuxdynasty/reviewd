package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// osRemoveAll and removeRetryDelay are variables so a test can make a removal
// fail and not wait.
var (
	osRemoveAll      = os.RemoveAll
	removeRetryDelay = 200 * time.Millisecond
)

// removeRetries is how many more times removeTree tries after "directory not
// empty", which is about two seconds at the default delay.
const removeRetries = 10

// removeTree deletes path even when the tree was made hard to delete. The
// engine's sandboxed shell can write the workspace, so pull-request code can
// leave a directory with mode 000 or a file with the immutable flag behind; a
// plain os.RemoveAll then fails and the workspace would stay on disk. The tree
// is made removable first, on a best-effort basis, and then removed. It does not
// cover everything: an ACL that denies delete, or a tree nested deeper than the
// path limit, can still make removal fail. The caller reports that failure, and
// Sweep moves such a directory aside so it cannot stop the daemon from starting.
//
// A review that timed out is killed with SIGKILL, and the kill lands a moment
// after the signal is sent. A build process can write one more file while the
// tree is being removed, so RemoveAll stops with "directory not empty" on a tree
// that is empty a moment later. That error alone is retried; any other error
// does not heal and is returned at once.
func removeTree(path string) error {
	var err error
	for attempt := 0; ; attempt++ {
		makeRemovable(path)
		if err = osRemoveAll(path); err == nil || !errors.Is(err, syscall.ENOTEMPTY) || attempt == removeRetries {
			return err
		}
		time.Sleep(removeRetryDelay)
	}
}

// makeRemovable gives the owner access to every directory under path and
// clears the OS's immutable flags. It uses Lstat and never follows a symlink,
// so a link planted in the tree cannot redirect a chmod outside of it. Errors
// are ignored here: the removal that follows reports what is still stuck.
func makeRemovable(path string) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&fs.ModeSymlink != 0 {
		return
	}
	clearImmutable(path, info)
	if !info.IsDir() {
		return
	}
	if info.Mode().Perm()&0o700 != 0o700 {
		_ = os.Chmod(path, info.Mode().Perm()|0o700)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return
	}
	for _, e := range entries {
		makeRemovable(filepath.Join(path, e.Name()))
	}
}
