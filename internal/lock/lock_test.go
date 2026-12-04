package lock

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestSecondAcquireFailsWhileTheFirstIsHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reviewd.lock")
	first, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire() error = %v", err)
	}
	if _, err := Acquire(path); !errors.Is(err, ErrLocked) {
		t.Fatalf("second Acquire() error = %v, want ErrLocked: two daemons would double-review", err)
	}
	if err := first.Release(); err != nil {
		t.Fatalf("Release() error = %v", err)
	}
	again, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire() after Release error = %v", err)
	}
	_ = again.Release()
}

func TestLockRecordsThePidAndIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "reviewd.lock")
	l, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()
	b, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(b)) != strconv.Itoa(os.Getpid()) {
		t.Errorf("lock file = %q, %v, want this process id", b, err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestHolderReportsWhoHoldsTheLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reviewd.lock")
	if pid, held := Holder(path); held {
		t.Errorf("Holder() = %d, true before anyone locked", pid)
	}
	l, _ := Acquire(path)
	pid, held := Holder(path)
	if !held || pid != os.Getpid() {
		t.Errorf("Holder() = %d, %v, want this process holding it", pid, held)
	}
	_ = l.Release()
	if _, held := Holder(path); held {
		t.Error("Holder() reports held after Release")
	}
}
