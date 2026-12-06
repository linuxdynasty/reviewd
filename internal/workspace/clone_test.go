package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCloneDirIsolatesMutationsFromSource(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "src")
	nested := filepath.Join(src, "00", "ab")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(nested, "entry")
	if err := os.WriteFile(srcFile, []byte("cached-object-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantTime := time.Date(2025, 3, 14, 15, 9, 26, 0, time.UTC)
	if err := os.Chtimes(srcFile, wantTime, wantTime); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "dst")
	if err := cloneDir(src, dst); err != nil {
		t.Fatalf("cloneDir() error = %v", err)
	}

	dstFile := filepath.Join(dst, "00", "ab", "entry")
	got, err := os.ReadFile(dstFile)
	if err != nil {
		t.Fatalf("ReadFile(dst) error = %v", err)
	}
	if string(got) != "cached-object-bytes" {
		t.Errorf("dst content = %q, want %q", got, "cached-object-bytes")
	}
	info, err := os.Stat(dstFile)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Truncate(time.Second).Equal(wantTime) {
		t.Errorf("dst mtime = %v, want %v", info.ModTime(), wantTime)
	}

	// Mutating and removing files in dst must never affect src.
	if err := os.WriteFile(dstFile, []byte("corrupted-by-pr"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "extra"), []byte("extra"), 0o644); err != nil {
		t.Fatal(err)
	}
	orig, err := os.ReadFile(srcFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(orig) != "cached-object-bytes" {
		t.Errorf("src was mutated through clone: got %q", orig)
	}
	if _, err := os.Stat(filepath.Join(src, "extra")); !os.IsNotExist(err) {
		t.Errorf("file written to clone appeared in src: %v", err)
	}
}

func TestCopyDirFallbackSkipsSymlinksAndEnforcesByteCap(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	reg := filepath.Join(src, "sub", "data")
	if err := os.WriteFile(reg, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantTime := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(reg, wantTime, wantTime); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "dst")
	if err := copyDirFallback(src, dst, 1024); err != nil {
		t.Fatalf("copyDirFallback() error = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "link")); !os.IsNotExist(err) {
		t.Errorf("symlink was copied into dst: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "sub", "data"))
	if err != nil || string(got) != "0123456789" {
		t.Errorf("copied regular file = %q, %v", got, err)
	}
	info, err := os.Stat(filepath.Join(dst, "sub", "data"))
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Truncate(time.Second).Equal(wantTime) {
		t.Errorf("fallback mtime = %v, want %v", info.ModTime(), wantTime)
	}

	// Exceeding the byte cap must fail and leave no partial destination.
	dstCap := filepath.Join(t.TempDir(), "dst-cap")
	if err := copyDirFallback(src, dstCap, 5); err == nil {
		t.Error("copyDirFallback() succeeded despite exceeding maxBytes")
	}
	if _, err := os.Stat(dstCap); !os.IsNotExist(err) {
		t.Errorf("partial destination survived byte-cap error: %v", err)
	}
}

func TestCopyDirFallbackChecksBudgetBeforeWritingDestination(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "big"), []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(t.TempDir(), "ro-parent")
	if err := os.MkdirAll(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })

	// Because dst's parent is read-only, attempting to create dst before checking
	// the byte budget would fail with permission denied instead of the byte-limit error.
	err := copyDirFallback(src, filepath.Join(parent, "dst"), 5)
	if err == nil || !strings.Contains(err.Error(), "exceeded byte limit") {
		t.Fatalf("copyDirFallback() error = %v, want exceeded byte limit before creating dst", err)
	}
}
