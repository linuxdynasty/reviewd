package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const testToken = "ghp_app_test_token_value"

// fakeGitHub is a small GitHub API serving one open pull request, o/r#7.
type fakeGitHub struct {
	t       *testing.T
	srv     *httptest.Server
	baseSHA string
	headSHA string
	login   string
	draft   bool
	// reviewsJSON is the body served for the pull request's existing reviews.
	reviewsJSON string
	// closed makes #7 merged: absent from the open list, present when fetched.
	closed bool
	// failPost makes posting a review fail.
	failPost bool
	// diffText and filesJSON replace the pull request's diff and file list.
	diffText, filesJSON string
	// checkRunsJSON overrides the check-runs response when non-empty.
	checkRunsJSON string
	// contentsJSON maps a repository path to its Contents API JSON response.
	contentsJSON map[string]string

	mu        sync.Mutex
	reviews   []map[string]any
	reactions int
	listed    int
	authSeen  []string
}

func newFakeGitHub(t *testing.T, baseSHA, headSHA string) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{t: t, baseSHA: baseSHA, headSHA: headSHA, login: "reviewd-bot",
		diffText:  "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n package a\n+var added = 2\n",
		filesJSON: `[{"filename":"a.go","status":"modified","additions":1,"deletions":0,"patch":"@@ -1 +1,2 @@\n package a\n+var added = 2"}]`}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.authSeen = append(g.authSeen, r.Header.Get("Authorization"))
	path := r.URL.Path
	switch {
	case path == "/user":
		fmt.Fprintf(w, `{"login":%q}`, g.login)
	case path == "/orgs/broken/repos":
		http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
	case path == "/orgs/ghost/repos":
		fmt.Fprint(w, `[{"full_name":"g/old","archived":true}]`)
	case path == "/orgs/o/repos":
		fmt.Fprint(w, `[{"full_name":"o/r"},{"full_name":"o/old","archived":true}]`)
	case path == "/repos/o/r":
		fmt.Fprint(w, `{"full_name":"o/r","default_branch":"main"}`)
	case path == "/repos/o/r/pulls/99":
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	case path == "/repos/o/r/pulls" && r.Method == http.MethodGet && g.closed:
		fmt.Fprint(w, `[]`)
	case path == "/repos/o/r/pulls" && r.Method == http.MethodGet:
		g.listed++
		fmt.Fprintf(w, `[{"number":7,"title":"feat: x","draft":%v,"head":{"sha":%q},"base":{"ref":"main","sha":%q,"repo":{"default_branch":"main"}},"user":{"login":"author"}}]`, g.draft, g.headSHA, g.baseSHA)
	case path == "/repos/o/r/pulls/7" && strings.Contains(r.Header.Get("Accept"), "diff"):
		fmt.Fprint(w, g.diffText)
	case path == "/repos/o/r/pulls/7":
		state, merged := "open", false
		if g.closed {
			state, merged = "closed", true
		}
		fmt.Fprintf(w, `{"number":7,"state":%q,"merged":%v,"title":"feat: x","body":"body","changed_files":1,"additions":1,"deletions":0,"head":{"sha":%q,"repo":{"id":9,"full_name":"o/r"}},"base":{"sha":%q,"ref":"main","repo":{"id":9,"full_name":"o/r"}},"user":{"login":"author"}}`, state, merged, g.headSHA, g.baseSHA)
	case path == "/repos/o/r/pulls/7/files":
		fmt.Fprint(w, g.filesJSON)
	case strings.HasSuffix(path, "/check-runs"):
		if g.checkRunsJSON != "" {
			fmt.Fprint(w, g.checkRunsJSON)
		} else {
			fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
		}
	case strings.HasPrefix(path, "/repos/o/r/contents/"):
		rel := strings.TrimPrefix(path, "/repos/o/r/contents/")
		if body, ok := g.contentsJSON[rel]; ok {
			fmt.Fprint(w, body)
		} else {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		}
	case strings.HasSuffix(path, "/actions/runs"):
		fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
	case path == "/repos/o/r/pulls/7/comments":
		fmt.Fprintf(w, `[{"id":10,"path":"a.go","line":2,"body":"P1: earlier finding","commit_id":"old","user":{"login":%q}}]`, g.login)
	case path == "/repos/o/r/pulls/7/reviews" && r.Method == http.MethodGet:
		if g.reviewsJSON != "" {
			fmt.Fprint(w, g.reviewsJSON)
		} else {
			fmt.Fprint(w, `[]`)
		}
	case path == "/repos/o/r/pulls/7/reviews" && r.Method == http.MethodPost && g.failPost:
		http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
	case path == "/repos/o/r/pulls/7/reviews" && r.Method == http.MethodPost:
		var body map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		g.reviews = append(g.reviews, body)
		fmt.Fprint(w, `{"id":555}`)
	case path == "/repos/o/r/issues/7/reactions":
		g.reactions++
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":1}`)
	default:
		g.t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		http.NotFound(w, r)
	}
}

func (g *fakeGitHub) snapshot() (reviews []map[string]any, reactions int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]map[string]any(nil), g.reviews...), g.reactions
}

// gitRemote creates a source repository with a base commit and a pull request
// head, and returns both ids.
func gitRemote(t *testing.T) (dir, base, head string) {
	t.Helper()
	return gitRemoteWith(t,
		map[string]string{"a.go": "package a\n", "AGENTS.md": "Maintainer rule.\n"},
		map[string]string{"a.go": "package a\nvar added = 2\n"}, nil)
}

// gitRemoteWith is gitRemote with chosen contents: the base commit holds
// baseFiles, and the head commit writes headFiles and deletes removed.
func gitRemoteWith(t *testing.T, baseFiles, headFiles map[string]string, removed []string) (dir, base, head string) {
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
	write := func(files map[string]string) {
		for name, body := range files {
			full := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(baseFiles)
	run("add", "-A")
	run("commit", "-q", "-m", "base")
	base = run("rev-parse", "HEAD")
	write(headFiles)
	for _, name := range removed {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	run("add", "-A")
	run("commit", "-q", "-m", "head")
	head = run("rev-parse", "HEAD")
	run("update-ref", "refs/pull/7/head", head)
	return dir, base, head
}
