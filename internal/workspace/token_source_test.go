package workspace

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestTokenForRepoProvidesPerRepoHeaderAndRedactsStderr(t *testing.T) {
	const dynToken = "ghs_DynamicRepoInstallToken987654321"
	cred := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + dynToken))

	var mu sync.Mutex
	var gotRepos []string

	dir := t.TempDir()
	envLog := filepath.Join(dir, "env.log")
	gitWrapper := scriptedGit(t, `case "$*" in *fetch*) env | sort > "`+envLog+`"; echo "fatal: auth failed for `+dynToken+` and `+cred+`" >&2; exit 1;; esac`)

	m := &Manager{
		Root: t.TempDir(),
		Git:  gitWrapper,
		RemoteURL: func(repo string) string {
			return "https://github.com/" + repo + ".git"
		},
		TokenForRepo: func(_ context.Context, repo string) (string, error) {
			mu.Lock()
			gotRepos = append(gotRepos, repo)
			mu.Unlock()
			return dynToken, nil
		},
	}

	_, err := m.Checkout(context.Background(), "org-a/repo-x", 12, strings.Repeat("a", 40))
	if err == nil {
		t.Fatal("Checkout() succeeded, want scripted fetch error")
	}
	if strings.Contains(err.Error(), dynToken) || strings.Contains(err.Error(), cred) {
		t.Errorf("error leaks dynamic token: %v", err)
	}
	if len(gotRepos) != 1 || gotRepos[0] != "org-a/repo-x" {
		t.Errorf("TokenForRepo called with %v, want [org-a/repo-x]", gotRepos)
	}
	envBytes, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatalf("read env log: %v", err)
	}
	envText := string(envBytes)
	wantHeader := "GIT_CONFIG_VALUE_0=Authorization: Basic " + cred
	if !strings.Contains(envText, wantHeader) {
		t.Errorf("git env missing dynamic token header %q:\n%s", wantHeader, envText)
	}
}

func TestTokenForRepoUsedForCheckoutAndBaseFetch(t *testing.T) {
	r := newRemote(t)
	base := r.commit("1", map[string]string{"AGENTS.md": "rule\n"})
	head := r.commit("2", map[string]string{"AGENTS.md": "rule\n", "a.go": "package a\n"})

	var calls []string
	m := &Manager{
		Root:      t.TempDir(),
		RemoteURL: r.url,
		TokenForRepo: func(_ context.Context, repo string) (string, error) {
			calls = append(calls, repo)
			return "ghs_PerRepoTokenValue1234567890", nil
		},
	}

	co, err := m.Checkout(context.Background(), "org-b/repo-y", 2, head)
	if err != nil {
		t.Fatalf("Checkout() error = %v", err)
	}
	defer co.Close()

	rules, err := co.ReadBase(context.Background(), base, []string{"AGENTS.md"})
	if err != nil {
		t.Fatalf("ReadBase() error = %v", err)
	}
	if rules["AGENTS.md"] != "rule\n" {
		t.Errorf("rules = %v", rules)
	}
	if len(calls) != 2 || calls[0] != "org-b/repo-y" || calls[1] != "org-b/repo-y" {
		t.Errorf("TokenForRepo calls = %v, want 2 calls for org-b/repo-y (Checkout + fetchBase)", calls)
	}
}

func TestTokenForRepoErrorFailsCheckoutCleanly(t *testing.T) {
	r := newRemote(t)
	sha := r.commit("5", map[string]string{"a.go": "package a\n"})
	m := &Manager{
		Root:      t.TempDir(),
		RemoteURL: r.url,
		TokenForRepo: func(context.Context, string) (string, error) {
			return "", errors.New("app not installed")
		},
	}
	_, err := m.Checkout(context.Background(), "org-c/repo-z", 5, sha)
	if err == nil || !strings.Contains(err.Error(), "app not installed") {
		t.Fatalf("Checkout() error = %v, want token source error", err)
	}
	if left := workDirs(t, m); len(left) != 0 {
		t.Errorf("leftover workspaces: %v", left)
	}
}
