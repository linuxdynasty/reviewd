package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

// The default cap is far above this, so a warm must leave the cache alone.
func TestDefaultGoBuildCacheCapKeepsASmallCache(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	entry := filepath.Join(dir, "entry")
	if err := os.WriteFile(entry, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	(&Manager{}).capGoBuildCache("o/r", dir)
	if _, err := os.Stat(entry); err != nil {
		t.Errorf("the default cap removed a one-byte cache: %v", err)
	}
}
