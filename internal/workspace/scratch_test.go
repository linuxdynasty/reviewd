package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fill writes what a build leaves behind: nested directories, then read-only
// files and directories, as Go's module cache does.
func fill(t *testing.T, scratch string) {
	t.Helper()
	deep := filepath.Join(scratch, "gomod", "cache", "download", "x")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(deep, "mod.zip")
	if err := os.WriteFile(f, []byte("zip"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(deep, 0o555); err != nil {
		t.Fatal(err)
	}
}

func TestCheckoutHasAScratchDirectoryInsideTheWorkspaceAndCloseRemovesItWithItsContents(t *testing.T) {
	r := newRemote(t)
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	m := newManager(t, r)
	co, err := m.Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(co.ScratchDir)
	if err != nil || !info.IsDir() {
		t.Fatalf("ScratchDir %q: %v", co.ScratchDir, err)
	}
	if !strings.HasPrefix(co.ScratchDir, co.Dir+string(filepath.Separator)) {
		t.Errorf("ScratchDir %q is outside the workspace %q, so nothing would remove it with the review", co.ScratchDir, co.Dir)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("ScratchDir mode = %v, want 0700", info.Mode().Perm())
	}
	if entries, _ := os.ReadDir(co.ScratchDir); len(entries) != 0 {
		t.Errorf("ScratchDir starts with %d entries, want none", len(entries))
	}

	fill(t, co.ScratchDir)
	co.Close()
	if _, err := os.Stat(co.ScratchDir); !os.IsNotExist(err) {
		t.Errorf("scratch %s still exists after Close: %v", co.ScratchDir, err)
	}
	if _, err := os.Stat(co.Dir); !os.IsNotExist(err) {
		t.Errorf("workspace %s still exists after Close: %v", co.Dir, err)
	}
}

func TestSweepRemovesTheScratchOfAReviewThatWasKilled(t *testing.T) {
	r := newRemote(t)
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	m := newManager(t, r)
	co, err := m.Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatal(err)
	}
	fill(t, co.ScratchDir) // never closed: the process was killed mid-review

	if err := m.Sweep(); err != nil {
		t.Fatalf("Sweep() error = %v", err)
	}
	if _, err := os.Stat(co.ScratchDir); !os.IsNotExist(err) {
		t.Errorf("scratch %s survived a restart: %v", co.ScratchDir, err)
	}
}

func TestScratchWritesDoNotShowUpAsChangesToTheReviewedCode(t *testing.T) {
	r := newRemote(t)
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	m := newManager(t, r)
	co, err := m.Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()
	fill(t, co.ScratchDir)
	got, err := co.Modified(context.Background())
	if err != nil || len(got) != 0 {
		t.Errorf("Modified() = %v, %v; build output in the scratch directory is not a change to the code", got, err)
	}
}
