package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// prServer serves one open pull request, o/r#7, and counts every write.
func prServer(t *testing.T, base, head string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":1}`)
			return
		}
		p := r.URL.Path
		switch {
		case p == "/user":
			fmt.Fprint(w, `{"login":"reviewd-bot"}`)
		case p == "/repos/o/r":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case p == "/repos/o/r/pulls":
			fmt.Fprintf(w, `[{"number":7,"title":"t","draft":false,"head":{"sha":%q},"base":{"ref":"main"},"user":{"login":"a"}}]`, head)
		case p == "/repos/o/r/pulls/7" && strings.Contains(r.Header.Get("Accept"), "diff"):
			fmt.Fprint(w, "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n package a\n+var added = 2\n")
		case p == "/repos/o/r/pulls/7":
			fmt.Fprintf(w, `{"number":7,"state":"open","title":"t","body":"b","head":{"sha":%q,"repo":{"id":9,"full_name":"o/r"}},"base":{"sha":%q,"ref":"main","repo":{"id":9,"full_name":"o/r"}},"user":{"login":"a"}}`, head, base)
		case p == "/repos/o/r/pulls/7/files":
			fmt.Fprint(w, `[]`)
		case strings.HasSuffix(p, "/check-runs"):
			fmt.Fprint(w, `{"check_runs":[]}`)
		case strings.HasSuffix(p, "/actions/runs"):
			fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
		case strings.HasSuffix(p, "/reviews"), strings.HasSuffix(p, "/comments"):
			fmt.Fprint(w, `[]`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, p)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &writes
}

func gitFixture(t *testing.T) (dir, base, head string) {
	t.Helper()
	dir = t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package a\n")
	run("add", "-A")
	run("commit", "-q", "-m", "base")
	base = run("rev-parse", "HEAD")
	write("package a\nvar added = 2\n")
	run("add", "-A")
	run("commit", "-q", "-m", "head")
	head = run("rev-parse", "HEAD")
	run("update-ref", "refs/pull/7/head", head)
	return dir, base, head
}

// runOnceE2E runs `once` against the fixtures with extra flags.
func runOnceE2E(t *testing.T, extra ...string) (stdout string, writes int32) {
	t.Helper()
	home := t.TempDir()
	remote, base, head := gitFixture(t)
	srv, writeCount := prServer(t, base, head)
	writeConfig(t, home, goodConfig(home))
	var out, errb bytes.Buffer
	args := append([]string{"once", "--repo", "o/r", "--engine", "echo"}, extra...)
	code := run(context.Background(), args, environment{
		stdout: &out, stderr: &errb, home: home, apiBase: srv.URL,
		remoteURL: func(string) string { return "file://" + remote },
		getenv:    func(k string) string { return map[string]string{"GH_TOKEN": token}[k] },
		lookPath:  func(n string) (string, error) { return "/usr/bin/" + n, nil },
	})
	if code != 0 {
		t.Fatalf("once exit = %d, stderr=%q", code, errb.String())
	}
	return out.String(), writeCount.Load()
}

func TestDryRunNeverWritesToGitHubEvenThoughTheReviewRuns(t *testing.T) {
	out, writes := runOnceE2E(t, "--dry-run")
	if writes != 0 {
		t.Fatalf("--dry-run made %d writes to GitHub, want none", writes)
	}
	for _, want := range []string{"DRY RUN", "o/r#7", "reviewed 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestWithoutDryRunTheReviewIsPosted(t *testing.T) {
	out, writes := runOnceE2E(t)
	if writes != 2 { // the review and the thumbs-up
		t.Errorf("writes = %d, want 2 (review + reaction); output:\n%s", writes, out)
	}
	if strings.Contains(out, "DRY RUN") {
		t.Errorf("a real run printed DRY RUN:\n%s", out)
	}
}

func TestDryRunWithPRReviewsExactlyThatPullRequestWithoutWriting(t *testing.T) {
	out, writes := runOnceE2E(t, "--dry-run", "--pr", "7")
	if writes != 0 || !strings.Contains(out, "reviewed 1") {
		t.Errorf("writes = %d, output:\n%s", writes, out)
	}
}

// TestRereviewFlagDoesNotBreakAFirstReview only shows that the flag leaves a
// head with no earlier review working end to end. That the flag reaches the poller
// and the reviewer is pinned in main_test.go and the app and poller tests.
func TestRereviewFlagDoesNotBreakAFirstReview(t *testing.T) {
	out, writes := runOnceE2E(t, "--rereview")
	if writes != 2 {
		t.Errorf("writes = %d, want 2 (review + reaction); output:\n%s", writes, out)
	}
}
