package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func checkoutWith(t *testing.T, files map[string]string, links map[string]string) *Checkout {
	t.Helper()
	r := newRemote(t)
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(r.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	sha := r.commit("7", files)
	m := newManager(t, r)
	co, err := m.Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(co.Close)
	return co
}

func TestLinesReadsFilesFromTheCheckout(t *testing.T) {
	co := checkoutWith(t, map[string]string{"a.go": "one\r\ntwo\nthree", "dir/b.go": "x\n"}, nil)

	lines, ok := co.Lines("a.go")
	if !ok || strings.Join(lines, "|") != "one|two|three" {
		t.Errorf("Lines(a.go) = %q, %v, want the three lines without line endings", lines, ok)
	}
	if lines, ok := co.Lines("dir/b.go"); !ok || len(lines) != 1 {
		t.Errorf("Lines(dir/b.go) = %q, %v", lines, ok)
	}
}

func TestLinesRefusesAnythingOutsideTheTrackedFiles(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("private data\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("x", MaxFileBytes+1)
	co := checkoutWith(t, map[string]string{"ok.go": "x\n", "big.txt": big, "sub/f.go": "y\n"},
		map[string]string{"link-abs": secret, "link-up": "../../../../../../etc/hosts"})

	for _, p := range []string{
		"missing.go", // does not exist
		"sub",        // a directory
		"big.txt",    // over the size cap
		"link-abs",   // symlink to a file outside the checkout
		"link-up",    // relative symlink that climbs out
		".git",       // git metadata
		".git/HEAD",  // inside git metadata
		".GIT",       // case-insensitive file systems
		".GIT/config",
		"sub/../../" + secret, // traversal
		"/etc/hosts",          // absolute
		"",                    // empty
	} {
		if lines, ok := co.Lines(p); ok {
			t.Errorf("Lines(%q) = %q, true; want it refused", p, lines)
		}
	}
}
