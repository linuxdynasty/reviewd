package workspace

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// plantTraps leaves in dir what pull-request code can leave behind through the
// sandboxed shell: a directory with mode 000 holding a file, and, where the OS
// has the flag, an immutable file. It restores permissions when the test ends
// so a failing test does not strand a directory t.TempDir cannot remove.
func plantTraps(t *testing.T, dir string) (locked, immutable string) {
	t.Helper()
	locked = filepath.Join(dir, "trap1", "inner")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	if runtime.GOOS != "darwin" {
		return locked, ""
	}
	immutable = filepath.Join(dir, "trap2", "f")
	if err := os.MkdirAll(filepath.Dir(immutable), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(immutable, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("chflags", "uchg", immutable).CombinedOutput(); err != nil {
		t.Logf("chflags uchg unavailable here (%v: %s); the immutable file is not planted", err, out)
		return locked, ""
	}
	t.Cleanup(func() { _ = exec.Command("chflags", "nouchg", immutable).Run() })
	return locked, immutable
}

func TestCloseRemovesAWorkspaceHoldingUnremovableLookingTrees(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so the trap proves nothing")
	}
	r := newRemote(t)
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	m := newManager(t, r)
	co, err := m.Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatal(err)
	}
	_, immutable := plantTraps(t, co.RepoDir)
	if immutable == "" && runtime.GOOS == "darwin" {
		t.Skip("could not set the immutable flag in this environment")
	}

	co.Close()

	if _, err := os.Stat(co.Dir); !os.IsNotExist(err) {
		t.Errorf("workspace %s survived Close: %v", co.Dir, err)
	}
}

func TestSweepRemovesAHostileWorkspaceAndStillOnlyTouchesReviewDirectories(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so the trap proves nothing")
	}
	m := &Manager{Root: t.TempDir()}
	stale := filepath.Join(m.Root, "work", "review-1")
	plantTraps(t, stale)
	keep := filepath.Join(m.Root, "work", "important", "thesis.txt")
	if err := os.MkdirAll(filepath.Dir(keep), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("do not delete"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := m.Sweep(); err != nil {
		t.Fatalf("Sweep() error = %v; one hostile workspace must not stop startup", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("Sweep left the hostile workspace: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("Sweep touched a directory that is not a review workspace: %v", err)
	}
}

// logBuffer collects log lines for assertions.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func failingRemove(string) error { return errors.New("stuck") }

func TestCloseLogsTheWorkspaceItCouldNotRemove(t *testing.T) {
	r := newRemote(t)
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	logs := &logBuffer{}
	m := newManager(t, r)
	m.Log = slog.New(slog.NewTextHandler(logs, nil))
	m.removeAll = failingRemove
	co, err := m.Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatal(err)
	}

	co.Close()

	out := logs.String()
	if !strings.Contains(out, co.Dir) || !strings.Contains(out, "stuck") || !strings.Contains(out, "level=WARN") {
		t.Errorf("Close logged %q, want a warning naming %s and the cause", out, co.Dir)
	}
	m.removeAll = nil
	_ = removeTree(co.Dir)
}

func TestSweepQuarantinesAWorkspaceItCannotRemoveAndKeepsGoing(t *testing.T) {
	logs := &logBuffer{}
	m := &Manager{Root: t.TempDir(), Log: slog.New(slog.NewTextHandler(logs, nil))}
	work := filepath.Join(m.Root, "work")
	for _, name := range []string{"review-1", "review-2"} {
		if err := os.MkdirAll(filepath.Join(work, name, "repo"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stuck := filepath.Join(work, "review-1")
	m.removeAll = func(p string) error {
		if p == stuck {
			return errors.New("stuck")
		}
		return removeTree(p)
	}

	if err := m.Sweep(); err != nil {
		t.Fatalf("Sweep() error = %v; a stuck directory must not stop startup", err)
	}
	if _, err := os.Stat(filepath.Join(work, "review-2")); !os.IsNotExist(err) {
		t.Errorf("Sweep stopped at the stuck directory and left review-2: %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "quarantine-review-1", "repo")); err != nil {
		t.Errorf("the stuck directory was not moved to quarantine: %v", err)
	}
	if _, err := os.Stat(stuck); !os.IsNotExist(err) {
		t.Errorf("review-1 was left in place after it was quarantined: %v", err)
	}
	if out := logs.String(); !strings.Contains(out, stuck) || !strings.Contains(out, "level=WARN") {
		t.Errorf("Sweep logged %q, want a warning naming %s", out, stuck)
	}
}

func TestSweepWarnsAndContinuesWhenQuarantineIsImpossible(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	logs := &logBuffer{}
	m := &Manager{Root: t.TempDir(), Log: slog.New(slog.NewTextHandler(logs, nil))}
	work := filepath.Join(m.Root, "work")
	if err := os.MkdirAll(filepath.Join(work, "review-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(work, 0o500); err != nil { // nothing can be unlinked or renamed in work/
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(work, 0o755) })

	if err := m.Sweep(); err != nil {
		t.Fatalf("Sweep() error = %v; it must warn and carry on", err)
	}
	if out := logs.String(); !strings.Contains(out, "review-1") || !strings.Contains(out, "level=WARN") {
		t.Errorf("Sweep logged %q, want a warning naming review-1", out)
	}
}

func TestSweepRetriesQuarantinedWorkspacesAtTheNextStart(t *testing.T) {
	m := &Manager{Root: t.TempDir()}
	old := filepath.Join(m.Root, "work", "quarantine-review-9", "repo")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(old)); !os.IsNotExist(err) {
		t.Errorf("Sweep left a quarantined workspace it created earlier: %v", err)
	}
}

func TestRemoveTreeRetriesAfterTransientDirectoryNotEmptyErrors(t *testing.T) {
	// A timed-out engine is killed with SIGKILL, which takes a moment to land.
	// A build process can write one more file while the removal walks the
	// directory, and RemoveAll then stops with "directory not empty". That is
	// transient, so the removal tries again.
	dir := filepath.Join(t.TempDir(), "review-1")
	if err := os.MkdirAll(filepath.Join(dir, "scratch", "gotmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	real := osRemoveAll
	defer func() { osRemoveAll = real }()
	calls := 0
	osRemoveAll = func(p string) error {
		calls++
		if calls <= 2 {
			return &os.PathError{Op: "unlinkat", Path: p, Err: syscall.ENOTEMPTY}
		}
		return real(p)
	}
	defer func(d time.Duration) { removeRetryDelay = d }(removeRetryDelay)
	removeRetryDelay = time.Millisecond

	if err := removeTree(dir); err != nil {
		t.Fatalf("removeTree() error = %v, want the retry to succeed once the writer is gone", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the tree is still there: %v", err)
	}
	if calls != 3 {
		t.Errorf("RemoveAll called %d times, want 3 (two transient failures, then success)", calls)
	}
}

func TestRemoveTreeGivesUpOnAnErrorThatRetryingCannotFix(t *testing.T) {
	dir := t.TempDir()
	real := osRemoveAll
	defer func() { osRemoveAll = real }()
	calls := 0
	osRemoveAll = func(p string) error {
		calls++
		return &os.PathError{Op: "unlinkat", Path: p, Err: syscall.EACCES}
	}
	defer func(d time.Duration) { removeRetryDelay = d }(removeRetryDelay)
	removeRetryDelay = time.Millisecond

	if err := removeTree(dir); err == nil {
		t.Fatal("removeTree() = nil, want the permission error")
	}
	if calls != 1 {
		t.Errorf("RemoveAll called %d times, want 1: a permission error does not heal", calls)
	}
}

func TestRemoveTreeReturnsTheErrorWhenTheDirectoryNeverEmpties(t *testing.T) {
	dir := t.TempDir()
	real := osRemoveAll
	defer func() { osRemoveAll = real }()
	osRemoveAll = func(p string) error {
		return &os.PathError{Op: "unlinkat", Path: p, Err: syscall.ENOTEMPTY}
	}
	defer func(d time.Duration) { removeRetryDelay = d }(removeRetryDelay)
	removeRetryDelay = time.Millisecond

	if err := removeTree(dir); err == nil {
		t.Fatal("removeTree() = nil, want the error after the retries run out")
	}
}

func TestRemoveTreeStopsAfterTheRetriesAreSpent(t *testing.T) {
	dir := t.TempDir()
	real := osRemoveAll
	defer func() { osRemoveAll = real }()
	calls := 0
	osRemoveAll = func(p string) error {
		calls++
		return &os.PathError{Op: "unlinkat", Path: p, Err: syscall.ENOTEMPTY}
	}
	defer func(d time.Duration) { removeRetryDelay = d }(removeRetryDelay)
	removeRetryDelay = time.Microsecond

	_ = removeTree(dir)
	// The literal is the point: at the default delay 10 retries are about two
	// seconds, and Close holds the per-repo lock for that long.
	if calls != 11 {
		t.Errorf("RemoveAll called %d times, want 11 (the first try and 10 retries): the wait is bounded", calls)
	}
}

func TestRemoveTreeMakesTheTreeRemovableAgainOnEveryAttempt(t *testing.T) {
	// A straggler can plant a directory with mode 000 between two attempts.
	dir := filepath.Join(t.TempDir(), "review-1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	real := osRemoveAll
	defer func() { osRemoveAll = real }()
	calls := 0
	osRemoveAll = func(p string) error {
		calls++
		if calls == 1 {
			trap := filepath.Join(p, "late")
			if err := os.MkdirAll(trap, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(trap, "f"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(trap, 0); err != nil {
				t.Fatal(err)
			}
			return &os.PathError{Op: "unlinkat", Path: p, Err: syscall.ENOTEMPTY}
		}
		return real(p)
	}
	defer func(d time.Duration) { removeRetryDelay = d }(removeRetryDelay)
	removeRetryDelay = time.Microsecond
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "late"), 0o755) })

	if err := removeTree(dir); err != nil {
		t.Fatalf("removeTree() error = %v, want the directory made removable before the second attempt", err)
	}
}

func TestAFileNamedAfterTheTokenDoesNotReachTheLogThroughARemovalError(t *testing.T) {
	// The engine's shell can read the token file and create a file named after it
	// that cannot be deleted; the removal error then names it.
	const tok = "ghp_Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6"
	r := newRemote(t)
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	logs := &logBuffer{}
	m := newManager(t, r)
	m.Token = tok
	m.Log = slog.New(slog.NewTextHandler(logs, nil))
	m.removeAll = func(p string) error {
		return &os.PathError{Op: "unlinkat", Path: filepath.Join(p, "repo", tok), Err: syscall.EACCES}
	}
	co, err := m.Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatal(err)
	}
	co.Close()
	if strings.Contains(logs.String(), tok) {
		t.Errorf("Close logged the token:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), co.Dir) {
		t.Errorf("Close lost the workspace path:\n%s", logs.String())
	}
	m.removeAll = nil
	_ = removeTree(co.Dir)
}

func TestSweepDoesNotLogATokenNamedFileEither(t *testing.T) {
	const tok = "ghp_Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6"
	logs := &logBuffer{}
	m := &Manager{Root: t.TempDir(), Token: tok, Log: slog.New(slog.NewTextHandler(logs, nil))}
	if err := os.MkdirAll(filepath.Join(m.Root, "work", "review-1", "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.removeAll = func(p string) error {
		return &os.PathError{Op: "unlinkat", Path: filepath.Join(p, tok), Err: syscall.EACCES}
	}
	if err := m.Sweep(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), tok) {
		t.Errorf("Sweep logged the token:\n%s", logs.String())
	}
}

func TestGitErrorTextThatNamesAFileLikeTheTokenIsWithheldNotJustRedacted(t *testing.T) {
	// git echoes the name of a file it cannot read, and the engine can create
	// one named after the token with a separator in place of the underscore, so
	// replacing the literal token is not enough.
	const tok = "ghp_Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6"
	m := &Manager{Token: tok}
	got := m.redact("fatal: unable to stat 'ghp-Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6': No such file")
	if strings.Contains(got, "Zx81QmN4") {
		t.Errorf("redact kept a form of the token: %q", got)
	}
	if clean := m.redact("fatal: not a git repository"); clean != "fatal: not a git repository" {
		t.Errorf("redact changed text that held no token: %q", clean)
	}
	if literal := m.redact("remote: " + tok); strings.Contains(literal, tok) {
		t.Errorf("redact kept the literal token: %q", literal)
	}
}

func TestEverySweepWarningWithholdsATokenNamedFile(t *testing.T) {
	// One stale review directory and one quarantined directory, both stuck on a
	// file named after the token, and a quarantine target that cannot be used.
	const tok = "ghp_Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6"
	logs := &logBuffer{}
	m := &Manager{Root: t.TempDir(), Token: tok, Log: slog.New(slog.NewTextHandler(logs, nil))}
	work := filepath.Join(m.Root, "work")
	for _, d := range []string{"review-1/repo", "quarantine-review-2/repo", "quarantine-review-1/repo"} {
		if err := os.MkdirAll(filepath.Join(work, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// quarantine-review-1 is not empty, so review-1 cannot be moved there.
	if err := os.WriteFile(filepath.Join(work, "quarantine-review-1", "repo", "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.removeAll = func(p string) error {
		return &os.PathError{Op: "unlinkat", Path: filepath.Join(p, tok), Err: syscall.EACCES}
	}
	if err := m.Sweep(); err != nil {
		t.Fatal(err)
	}
	out := logs.String()
	if strings.Contains(out, tok) || strings.Contains(out, "Zx81QmN4") {
		t.Errorf("Sweep logged the token:\n%s", out)
	}
	for _, want := range []string{"quarantined workspace still cannot be removed", "cannot be removed or moved aside"} {
		if !strings.Contains(out, want) {
			t.Errorf("Sweep did not log %q, so that path was not exercised:\n%s", want, out)
		}
	}
}
