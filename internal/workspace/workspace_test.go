package workspace

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const secretToken = "ghp_workspace_secret_token_123"

// git runs git in dir for test setup, failing the test on error.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// remote is a source repository standing in for GitHub.
type remote struct {
	t   *testing.T
	dir string
}

func newRemote(t *testing.T) *remote {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	return &remote{t: t, dir: dir}
}

// commit writes files, commits them, and points refs/pull/<pr>/head at it.
func (r *remote) commit(pr string, files map[string]string) string {
	r.t.Helper()
	for name, body := range files {
		p := filepath.Join(r.dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	git(r.t, r.dir, "add", "-A")
	git(r.t, r.dir, "commit", "-q", "-m", "c")
	sha := git(r.t, r.dir, "rev-parse", "HEAD")
	git(r.t, r.dir, "update-ref", "refs/pull/"+pr+"/head", sha)
	return sha
}

func (r *remote) url(string) string { return "file://" + r.dir }

func newManager(t *testing.T, r *remote) *Manager {
	t.Helper()
	return &Manager{Root: t.TempDir(), RemoteURL: r.url, Token: secretToken}
}

func TestCheckoutExposesTheFilesAtThePullRequestHead(t *testing.T) {
	r := newRemote(t)
	sha := r.commit("7", map[string]string{"a.go": "package a\n", "sub/b.go": "package b\n"})
	m := newManager(t, r)

	co, err := m.Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatalf("Checkout() error = %v", err)
	}
	defer co.Close()

	if got := git(t, co.RepoDir, "rev-parse", "HEAD"); got != sha {
		t.Errorf("HEAD = %s, want %s", got, sha)
	}
	if b, err := os.ReadFile(filepath.Join(co.RepoDir, "sub", "b.go")); err != nil || string(b) != "package b\n" {
		t.Errorf("sub/b.go = %q, %v", b, err)
	}
	if !strings.HasPrefix(co.RepoDir, co.Dir) || co.Dir == co.RepoDir {
		t.Errorf("RepoDir %q must sit inside the narrower workspace Dir %q so a packet can sit beside it", co.RepoDir, co.Dir)
	}
}

func TestCheckoutRefusesAHeadThatMoved(t *testing.T) {
	r := newRemote(t)
	old := r.commit("7", map[string]string{"a.go": "v1\n"})
	r.commit("7", map[string]string{"a.go": "v2\n"}) // the author pushed again
	m := newManager(t, r)

	if _, err := m.Checkout(context.Background(), "o/r", 7, old); err == nil || !strings.Contains(err.Error(), "moved") {
		t.Fatalf("Checkout() error = %v, want a head-moved error so the review never mixes two commits", err)
	}
	if left := workDirs(t, m); len(left) != 0 {
		t.Errorf("leftover workspaces after a failed checkout: %v", left)
	}
}

func workDirs(t *testing.T, m *Manager) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(m.Root, "work"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestCloseRemovesTheWorkspaceAndKeepsTheCache(t *testing.T) {
	r := newRemote(t)
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	m := newManager(t, r)

	co, err := m.Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatal(err)
	}
	dir := co.Dir
	co.Close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("workspace %s still exists after Close: %v", dir, err)
	}
	co.Close() // closing twice must be harmless

	sha2 := r.commit("8", map[string]string{"a.go": "y\n"})
	co2, err := m.Checkout(context.Background(), "o/r", 8, sha2)
	if err != nil {
		t.Fatalf("second Checkout() error = %v", err)
	}
	co2.Close()
}

func TestConcurrentCheckoutsOfOneRepo(t *testing.T) {
	r := newRemote(t)
	shas := map[string]string{}
	for _, pr := range []string{"1", "2", "3", "4", "5", "6"} {
		shas[pr] = r.commit(pr, map[string]string{"f" + pr + ".txt": pr})
	}
	m := newManager(t, r)

	var wg sync.WaitGroup
	errs := make(chan error, len(shas))
	for pr, sha := range shas {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n := int(pr[0] - '0')
			co, err := m.Checkout(context.Background(), "o/r", n, sha)
			if err != nil {
				errs <- err
				return
			}
			defer co.Close()
			if _, err := os.Stat(filepath.Join(co.RepoDir, "f"+pr+".txt")); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent checkout: %v", err)
	}
}

func TestSweepRemovesWorkspacesLeftByACrash(t *testing.T) {
	r := newRemote(t)
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	m := newManager(t, r)
	co, err := m.Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatal(err)
	}
	_ = co // never closed: the process "crashed"

	if err := m.Sweep(); err != nil {
		t.Fatalf("Sweep() error = %v", err)
	}
	if left := workDirs(t, m); len(left) != 0 {
		t.Errorf("Sweep left %v", left)
	}
	if _, err := m.Checkout(context.Background(), "o/r", 7, sha); err != nil {
		t.Errorf("Checkout after Sweep error = %v", err)
	}
}

// recordingGit wraps real git and records argv and the environment.
func recordingGit(t *testing.T) (script, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	script = filepath.Join(dir, "git")
	body := "#!/bin/sh\n{ echo \"ARGS: $*\"; env | sort; } >> " + log + "\nexec git \"$@\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, log
}

func TestTokenReachesGitOnlyThroughTheEnvironment(t *testing.T) {
	r := newRemote(t)
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	m := newManager(t, r)
	var log string
	m.Git, log = recordingGit(t)

	co, err := m.Checkout(context.Background(), "o/r", 7, sha)
	if err != nil {
		t.Fatal(err)
	}
	co.Close()

	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "ARGS:") && strings.Contains(line, secretToken) {
			t.Errorf("token appears in git's arguments, visible to every process: %s", line)
		}
	}
	if !strings.Contains(string(b), "GIT_CONFIG_KEY_0=http.extraHeader") {
		t.Error("git was not given the auth header through GIT_CONFIG_* environment variables")
	}
	if !strings.Contains(string(b), "GIT_TERMINAL_PROMPT=0") {
		t.Error("git may prompt for credentials and hang the daemon")
	}
}

func TestGitErrorsNeverContainTheToken(t *testing.T) {
	m := &Manager{Root: t.TempDir(), Token: secretToken,
		RemoteURL: func(string) string { return "https://x-access-token:" + secretToken + "@127.0.0.1:1/none.git" }}
	_, err := m.Checkout(context.Background(), "o/r", 7, strings.Repeat("a", 40))
	if err == nil {
		t.Fatal("Checkout() succeeded against an unreachable remote")
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Errorf("error leaks the token: %v", err)
	}
}

func TestCheckoutRejectsHostileRepoNamesAndShas(t *testing.T) {
	r := newRemote(t)
	good := r.commit("7", map[string]string{"a.go": "x\n"}) // a valid checkout would succeed, so only validation can refuse
	m := newManager(t, r)
	for _, c := range []struct{ repo, sha, want string }{
		{"../escape", good, "invalid repository name"},
		{"o/r/extra", good, "invalid repository name"},
		{"o/..", good, "invalid repository name"},
		{"o/r", "--upload-pack=evil", "not a full commit id"},
		{"o/r", "abc", "not a full commit id"},
	} {
		_, err := m.Checkout(context.Background(), c.repo, 7, c.sha)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Checkout(%q, %q) error = %v, want %q before git runs", c.repo, c.sha, err, c.want)
		}
	}
	if _, err := os.Stat(filepath.Join(m.Root, "escape.git")); err == nil {
		t.Error("a hostile repository name created a directory outside the cache")
	}
}

// scriptedGit writes a git wrapper whose body runs before delegating to real git.
func scriptedGit(t *testing.T, body string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "git")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body+"\nexec git \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestGitStderrIsRedactedEvenWhenItEchoesTheCredential(t *testing.T) {
	r := newRemote(t)
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	m := newManager(t, r)
	cred := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + secretToken))
	m.Git = scriptedGit(t, "case \"$*\" in *fetch*) echo \"fatal: bad url "+secretToken+" and header "+cred+"\" >&2; exit 1;; esac")

	_, err := m.Checkout(context.Background(), "o/r", 7, sha)
	if err == nil {
		t.Fatal("Checkout() succeeded, want the scripted fetch failure")
	}
	if strings.Contains(err.Error(), secretToken) || strings.Contains(err.Error(), cred) {
		t.Errorf("error leaks the credential: %v", err)
	}
	if !strings.Contains(err.Error(), "fatal: bad url") {
		t.Errorf("error = %v, want git's message kept for the operator", err)
	}
}

func TestFailedWorktreeAddLeavesNoWorkspace(t *testing.T) {
	r := newRemote(t)
	sha := r.commit("7", map[string]string{"a.go": "x\n"})
	m := newManager(t, r)
	m.Git = scriptedGit(t, "case \"$*\" in *worktree*) echo 'fatal: disk full' >&2; exit 1;; esac")

	if _, err := m.Checkout(context.Background(), "o/r", 7, sha); err == nil {
		t.Fatal("Checkout() succeeded, want the scripted worktree failure")
	}
	if left := workDirs(t, m); len(left) != 0 {
		t.Errorf("leftover workspaces after a failed worktree add: %v", left)
	}
}
