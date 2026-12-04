package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const baseCfg = "[[proof_rules]]\nid = \"base-rule\"\n"

func TestReadBaseFileReadsTheBaseCommitNotThePullRequest(t *testing.T) {
	r := newRemote(t)
	base := r.commit("1", map[string]string{".reviewd.toml": baseCfg})
	// The pull request rewrites the proof config to drop its own rules.
	head := r.commit("7", map[string]string{".reviewd.toml": "# nothing to prove\n"})
	co, err := newManager(t, r).Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()
	if b, _ := os.ReadFile(filepath.Join(co.RepoDir, ".reviewd.toml")); string(b) != "# nothing to prove\n" {
		t.Fatalf("test setup: the checkout holds %q, want the pull request's file", b)
	}

	body, found, err := co.ReadBaseFile(context.Background(), base, ".reviewd.toml", 1<<10)
	if err != nil || !found {
		t.Fatalf("ReadBaseFile() = found %v, error %v", found, err)
	}
	if body != baseCfg {
		t.Errorf("body = %q, want the base commit's file", body)
	}
}

func TestReadBaseFileReportsAFileAbsentFromTheBase(t *testing.T) {
	r := newRemote(t)
	base := r.commit("1", map[string]string{"a.go": "package a\n"})
	// Only the pull request adds the file; it must not count.
	head := r.commit("7", map[string]string{".reviewd.toml": baseCfg})
	co, err := newManager(t, r).Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()

	body, found, err := co.ReadBaseFile(context.Background(), base, ".reviewd.toml", 1<<10)
	if err != nil || found || body != "" {
		t.Errorf("ReadBaseFile() = %q, found %v, error %v; want not found", body, found, err)
	}
}

func TestReadBaseFileRejectsSymlinksSubmodulesDirectoriesAndOversizedFiles(t *testing.T) {
	r := newRemote(t)
	if err := os.Symlink("/etc/hosts", filepath.Join(r.dir, "link.toml")); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(r.dir, "subm.toml")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, inner, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(inner, "f"), []byte(baseCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, inner, "add", "-A")
	git(t, inner, "commit", "-q", "-m", "c")
	base := r.commit("1", map[string]string{"dir.toml/x": "x\n", "big.toml": strings.Repeat("x", 2000), "ok.toml": baseCfg})
	if got := git(t, r.dir, "ls-tree", base, "subm.toml"); !strings.HasPrefix(got, "160000 commit") {
		t.Fatalf("test setup: subm.toml = %q, want a gitlink", got)
	}
	co, err := newManager(t, r).Checkout(context.Background(), "o/r", 1, base)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()

	for _, p := range []string{"link.toml", "subm.toml", "dir.toml", "big.toml"} {
		body, found, err := co.ReadBaseFile(context.Background(), base, p, 1000)
		if !errors.Is(err, ErrUnusableBaseFile) || found || body != "" {
			t.Errorf("ReadBaseFile(%q) = %q, found %v, error %v; want ErrUnusableBaseFile", p, body, found, err)
		}
	}
	if _, found, err := co.ReadBaseFile(context.Background(), base, "ok.toml", 1000); err != nil || !found {
		t.Errorf("ReadBaseFile(regular file) = found %v, error %v", found, err)
	}
}

func TestReadBaseFileRejectsBadInput(t *testing.T) {
	r := newRemote(t)
	base := r.commit("1", map[string]string{"a": "x"})
	co, err := newManager(t, r).Checkout(context.Background(), "o/r", 1, base)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()
	if _, _, err := co.ReadBaseFile(context.Background(), "--output=evil", "a", 10); err == nil || errors.Is(err, ErrUnusableBaseFile) {
		t.Errorf("ReadBaseFile(option-shaped id) error = %v, want a plain rejection", err)
	}
	for _, p := range []string{"../etc/passwd", "/abs", "a/../b", ""} {
		if _, _, err := co.ReadBaseFile(context.Background(), base, p, 10); err == nil || errors.Is(err, ErrUnusableBaseFile) {
			t.Errorf("ReadBaseFile(%q) error = %v, want a plain rejection", p, err)
		}
	}
}

// A "." segment is a relative path, but git lists a directory's entries for
// it. None of those entries is the file that was asked for.
func TestReadBaseFileNeverReturnsAnEntryItWasNotAskedFor(t *testing.T) {
	r := newRemote(t)
	base := r.commit("1", map[string]string{"a.toml": "first at the root\n", "dir.toml/x": "inside\n"})
	co, err := newManager(t, r).Checkout(context.Background(), "o/r", 1, base)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()
	for _, p := range []string{".", "dir.toml/."} {
		body, found, err := co.ReadBaseFile(context.Background(), base, p, 1000)
		if err != nil || found || body != "" {
			t.Errorf("ReadBaseFile(%q) = %q, found %v, error %v; want not found", p, body, found, err)
		}
	}
}
