package workspace

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

func writeTree(t *testing.T, co *Checkout, rel, body string) {
	t.Helper()
	p := filepath.Join(co.RepoDir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func finding(file, quote string) findings.Finding {
	return findings.Finding{
		Severity: "P2", Confidence: "high", Class: "c", Title: "t", File: file, Line: 2, Quote: quote,
		Contract: "c", Verification: "v",
	}
}

func TestLinesReadTheReviewedCommitNotTheWorkingTree(t *testing.T) {
	co := checkoutWith(t, map[string]string{"a.go": "package a\nvar committed = 1\n"}, nil)
	// The engine's shell (or gofmt -w, go generate) rewrites the checkout.
	writeTree(t, co, "a.go", "package a\nvar tampered = 2\n")

	lines, ok := co.Lines("a.go")
	if !ok || strings.Join(lines, "|") != "package a|var committed = 1" {
		t.Fatalf("Lines(a.go) = %q, %v, want the committed content", lines, ok)
	}

	rep := findings.Report{Findings: []findings.Finding{
		finding("a.go", "var tampered = 2"), finding("a.go", "var committed = 1"),
	}}
	got := findings.Check(rep, findings.ParseDiff(""), co)
	if len(got.Rejected) != 1 || got.Rejected[0].Finding.Quote != "var tampered = 2" {
		t.Errorf("rejected = %+v, want only the quote of text that is not in the commit", got.Rejected)
	}
	if n := len(got.Inline) + len(got.BodyOnly); n != 1 {
		t.Errorf("accepted %d findings, want the one quoting the committed text", n)
	}
}

func TestLinesRefuseWhatIsOnlyInTheWorkingTree(t *testing.T) {
	co := checkoutWith(t, map[string]string{"a.go": "x\n"}, nil)
	writeTree(t, co, "planted.go", "package planted\n")
	writeTree(t, co, "sub/planted.go", "package planted\n")

	for _, p := range []string{"planted.go", "sub/planted.go"} {
		if lines, ok := co.Lines(p); ok {
			t.Errorf("Lines(%q) = %q, true; want it refused: it is not in the commit", p, lines)
		}
	}
}

func TestLinesRefuseASubmoduleAndAControlCharacterPath(t *testing.T) {
	r := newRemote(t)
	inner := filepath.Join(r.dir, "subm")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, inner, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(inner, "f"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, inner, "add", "-A")
	git(t, inner, "commit", "-q", "-m", "c")
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	co, err := newManager(t, r).Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(co.Close)
	if got := git(t, r.dir, "ls-tree", sha, "subm"); !strings.HasPrefix(got, "160000 commit") {
		t.Fatalf("test setup: subm = %q, want a gitlink", got)
	}

	for _, p := range []string{"subm", "subm/f", "a.go\n", "a\x00.go", "a.go\t"} {
		if lines, ok := co.Lines(p); ok {
			t.Errorf("Lines(%q) = %q, true; want it refused", p, lines)
		}
	}
}

func TestModifiedReportsWhatTheEngineChanged(t *testing.T) {
	co := checkoutWith(t, map[string]string{"a.go": "one\n", "b.go": "two\n"}, nil)

	clean, err := co.Modified(context.Background())
	if err != nil || len(clean) != 0 {
		t.Fatalf("Modified() on an untouched checkout = %q, %v, want nothing", clean, err)
	}

	writeTree(t, co, "a.go", "changed\n")
	writeTree(t, co, "new.txt", "planted\n")
	if err := os.Remove(filepath.Join(co.RepoDir, "b.go")); err != nil {
		t.Fatal(err)
	}
	got, err := co.Modified(context.Background())
	if err != nil {
		t.Fatalf("Modified() error = %v", err)
	}
	if want := []string{"a.go", "b.go", "new.txt"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Modified() = %q, want %q", got, want)
	}
}

func TestModifiedIgnoresARewrittenGitPointer(t *testing.T) {
	co := checkoutWith(t, map[string]string{"a.go": "one\n", "b.go": "two\n"}, nil)
	// The sandboxed shell can rewrite repo/.git to aim git somewhere else.
	other := t.TempDir()
	git(t, other, "init", "-q")
	if err := os.WriteFile(filepath.Join(co.RepoDir, ".git"), []byte("gitdir: "+filepath.Join(other, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTree(t, co, "a.go", "changed\n")

	got, err := co.Modified(context.Background())
	if err != nil {
		t.Fatalf("Modified() error = %v", err)
	}
	if !reflect.DeepEqual(got, []string{"a.go"}) {
		t.Errorf("Modified() = %q, want only a.go: following a repointed .git would also list the untouched b.go", got)
	}
}

// TestModifiedNeverRunsAConfiguredCommandFromARepositoryTheEngineCanWrite pins
// the way out of the sandbox the fifth review found: a pull request that holds a
// gitlink lets sandboxed code plant a repository at that path, and a git status
// that looks inside it runs that repository's filter.*.clean command as the
// daemon user, outside the sandbox.
func TestModifiedNeverRunsAConfiguredCommandFromARepositoryTheEngineCanWrite(t *testing.T) {
	r := newRemote(t)
	inner := filepath.Join(r.dir, "subm")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, inner, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(inner, "f"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, inner, "add", "-A")
	git(t, inner, "commit", "-q", "-m", "c")
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	co, err := newManager(t, r).Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(co.Close)

	// What the engine's shell can do: put a repository where the gitlink is,
	// with a clean filter that runs a command, and a file that needs the filter.
	marker := filepath.Join(t.TempDir(), "ran")
	planted := filepath.Join(co.RepoDir, "subm")
	git(t, planted, "init", "-q", "-b", "main")
	git(t, planted, "config", "filter.x.clean", "touch "+marker+"; cat")
	if err := os.WriteFile(filepath.Join(planted, ".gitattributes"), []byte("f filter=x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(planted, "f"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, planted, "add", "-A")
	git(t, planted, "commit", "-q", "-m", "p")
	if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	// Same length as before, so status has to hash the file again.
	if err := os.WriteFile(filepath.Join(planted, "f"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := co.Modified(context.Background()); err != nil {
		t.Fatalf("Modified() error = %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("Modified() ran a command that the sandboxed code planted in a nested repository, outside the sandbox")
	}
}
