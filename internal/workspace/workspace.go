// Package workspace prepares the checkout an engine reviews: a cached bare
// repository per target, plus a throwaway detached worktree of one pull
// request head per review.
//
// The worktree lives in a directory of its own so the review packet can sit
// beside it, and the engine's workspace root is that directory rather than the
// whole disk. The GitHub token reaches git only through its environment, never
// through arguments or stored configuration.
package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/linuxdynasty/reviewd/internal/poster"
)

const (
	defaultFetchDepth = 100
	fetchTimeout      = 5 * time.Minute
	maxGitOutput      = 4096
)

var (
	repoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9._-]+$`)
	commit   = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

// Manager creates checkouts under Root.
type Manager struct {
	// Root holds the bare-repository cache (repos/) and live workspaces (work/).
	Root string
	// Git is the git binary. Empty means "git" from PATH.
	Git string
	// Go is the go binary used to warm per-repo Go caches. Empty means "go"
	// from PATH.
	Go string
	// GoWarmTimeout bounds warming a repository's Go caches. Zero means 3m.
	GoWarmTimeout time.Duration
	// Token authenticates fetches. Empty means anonymous.
	Token string
	// TokenForRepo returns the token used to authenticate fetches of repo
	// ("owner/name"). When nil, Token is used instead.
	TokenForRepo func(ctx context.Context, repo string) (string, error)
	// RemoteURL returns the URL to fetch "owner/name" from. Nil means GitHub.
	RemoteURL func(repo string) string
	// FetchDepth is how much history to fetch for the head. Zero means 100.
	FetchDepth int
	// Log receives warnings about workspaces that could not be removed. Nil
	// uses slog.Default.
	Log *slog.Logger

	// removeAll deletes a workspace tree. Nil means removeTree; tests replace it.
	removeAll    func(path string) error
	locks        sync.Map // lowercase repo -> *sync.Mutex
	goCacheLocks sync.Map // lowercase repo -> *sync.RWMutex
	// maxGoBuildBytes overrides the per-repository build cache cap in tests.
	maxGoBuildBytes int64
	goModMu         sync.Mutex
	goModRefs       map[string]int
	goModRetired    map[string]struct{}
}

// Checkout is a pull request head checked out for one review.
type Checkout struct {
	// Dir is the workspace root to hand the engine.
	Dir string
	// RepoDir is the checked-out repository, inside Dir.
	RepoDir string
	// ScratchDir is an empty directory inside Dir for the engine's build output
	// and caches. It goes away with the workspace: Close removes it, and Sweep
	// removes it after a crash, so nothing depends on the model cleaning up.
	ScratchDir string

	m        *Manager
	repo     string
	url      string
	bare     string
	sha      string // the reviewed head
	gitDir   string // git's administrative directory for the worktree, outside Dir
	goModDir string // refcounted GOMODCACHE directory held by this checkout
	once     sync.Once
}

func (m *Manager) gitBin() string {
	if m.Git != "" {
		return m.Git
	}
	return "git"
}

func (m *Manager) lock(repo string) *sync.Mutex {
	l, _ := m.locks.LoadOrStore(strings.ToLower(repo), &sync.Mutex{})
	return l.(*sync.Mutex)
}

func (m *Manager) bareDir(repo string) string {
	return filepath.Join(m.Root, "repos", strings.ToLower(repo)+".git")
}

// Checkout fetches pull request pr of repo and checks out sha, which must be
// the commit the packet was built from. If the pull request head is no longer
// sha, it fails rather than review a different commit than the one described.
func (m *Manager) Checkout(ctx context.Context, repo string, pr int, sha string) (*Checkout, error) {
	if !repoName.MatchString(repo) || strings.Contains(repo, "..") || strings.Count(repo, "/") != 1 {
		return nil, fmt.Errorf("workspace: invalid repository name %q", repo)
	}
	if !commit.MatchString(sha) {
		return nil, fmt.Errorf("workspace: %q is not a full commit id", sha)
	}
	mu := m.lock(repo)
	mu.Lock()
	defer mu.Unlock()

	bare := m.bareDir(repo)
	if _, err := os.Stat(bare); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(bare), 0o700); err != nil {
			return nil, fmt.Errorf("workspace: %w", err)
		}
		if _, err := m.run(ctx, "", "init", "--bare", "-q", bare); err != nil {
			return nil, err
		}
	}

	url := "https://github.com/" + repo + ".git"
	if m.RemoteURL != nil {
		url = m.RemoteURL(repo)
	}
	depth := m.FetchDepth
	if depth < 1 {
		depth = defaultFetchDepth
	}
	ref := "refs/reviewd/pr/" + strconv.Itoa(pr)
	fctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	if _, err := m.runRepoURL(fctx, bare, repo, url, "fetch", "-q", "--no-tags", "--depth="+strconv.Itoa(depth),
		url, "+refs/pull/"+strconv.Itoa(pr)+"/head:"+ref); err != nil {
		return nil, err
	}
	got, err := m.run(ctx, bare, "rev-parse", ref+"^{commit}")
	if err != nil {
		return nil, err
	}
	if got = strings.TrimSpace(got); got != sha {
		return nil, fmt.Errorf("workspace: pull request head moved: reviewing %s but GitHub now has %s", sha, got)
	}

	work := filepath.Join(m.Root, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	dir, err := os.MkdirTemp(work, "review-")
	if err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	scratch := filepath.Join(dir, "scratch")
	if err := os.Mkdir(scratch, 0o700); err != nil {
		_ = m.remove(dir)
		return nil, fmt.Errorf("workspace: %w", err)
	}
	repoDir := filepath.Join(dir, "repo")
	if _, err := m.run(ctx, bare, "worktree", "add", "--detach", "-q", repoDir, sha); err != nil {
		_ = m.remove(dir)
		return nil, err
	}
	gitDir, err := worktreeGitDir(repoDir)
	if err != nil {
		_, _ = m.run(ctx, bare, "worktree", "remove", "--force", repoDir)
		_ = m.remove(dir)
		return nil, fmt.Errorf("workspace: %w", err)
	}
	return &Checkout{Dir: dir, RepoDir: repoDir, ScratchDir: scratch, m: m, repo: repo, url: url, bare: bare, sha: sha, gitDir: gitDir}, nil
}

// Close removes the workspace. It is safe to call more than once.
func (c *Checkout) Close() {
	c.once.Do(func() {
		func() {
			mu := c.m.lock(c.repo)
			mu.Lock()
			defer mu.Unlock()
			_, _ = c.m.run(context.Background(), c.bare, "worktree", "remove", "--force", c.RepoDir)
			if err := c.m.remove(c.Dir); err != nil {
				c.m.log().Warn("workspace not removed; it stays on disk until the next daemon start", "path", c.Dir, "error", c.m.safe(err))
			}
			_, _ = c.m.run(context.Background(), c.bare, "worktree", "prune")
		}()
		c.releaseGoMod()
	})
}

// Sweep removes workspaces and git lock files left behind by a crash and prunes
// the worktree records that pointed at them. Call it at startup, while holding
// the state-directory lock and with no review running.
func (m *Manager) Sweep() error {
	work := filepath.Join(m.Root, "work")
	entries, err := os.ReadDir(work)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("workspace: sweep: %w", err)
	}
	for _, e := range entries {
		// Only what Checkout creates, and what this sweep renamed: a state
		// directory that happens to hold other files under work/ must not lose
		// them. One stuck directory must not stop the daemon from starting.
		switch {
		case e.IsDir() && strings.HasPrefix(e.Name(), "review-"):
			m.sweepOne(work, e.Name(), true)
		case e.IsDir() && strings.HasPrefix(e.Name(), quarantinePrefix):
			m.sweepOne(work, e.Name(), false)
		}
	}
	m.sweepGoCaches()
	bares, _ := filepath.Glob(filepath.Join(m.Root, "repos", "*", "*.git"))
	for _, b := range bares {
		if err := clearGitLocks(b); err != nil {
			return fmt.Errorf("workspace: sweep: %w", err)
		}
		if _, err := m.run(context.Background(), b, "worktree", "prune"); err != nil {
			return fmt.Errorf("workspace: sweep: %w", err)
		}
	}
	return nil
}

// quarantinePrefix names a workspace Sweep could not remove and moved aside.
const quarantinePrefix = "quarantine-"

// sweepOne removes work/name. If it cannot, it logs why and, when quarantine is
// true, renames the directory so a later start retries it; a failure to do even
// that is logged too. It never returns an error because a daemon that refuses
// to start over one stuck directory is worse than a directory left on disk.
func (m *Manager) sweepOne(work, name string, quarantine bool) {
	path := filepath.Join(work, name)
	err := m.remove(path)
	if err == nil {
		return
	}
	if !quarantine {
		m.log().Warn("quarantined workspace still cannot be removed", "path", path, "error", m.safe(err))
		return
	}
	dest := filepath.Join(work, quarantinePrefix+name)
	if rerr := os.Rename(path, dest); rerr != nil {
		m.log().Warn("stale workspace cannot be removed or moved aside; continuing", "path", path, "error", m.safe(err), "rename_error", rerr)
		return
	}
	m.log().Warn("stale workspace cannot be removed; moved aside to retry at the next start", "path", path, "quarantined", dest, "error", m.safe(err))
}

// safe returns err's text for a log line. A removal error names the file it
// could not delete, and the engine's shell can read the token and create a file
// named after it, so the text goes through redact.
func (m *Manager) safe(err error) string { return m.redact(err.Error()) }

func (m *Manager) remove(path string) error {
	if m.removeAll != nil {
		return m.removeAll(path)
	}
	return removeTree(path)
}

func (m *Manager) log() *slog.Logger {
	if m.Log != nil {
		return m.Log
	}
	return slog.Default()
}

// run executes git, with gitDir as --git-dir when not empty, and returns its
// stdout. The token is redacted from any error.
func (m *Manager) run(ctx context.Context, gitDir string, args ...string) (string, error) {
	return m.runWithToken(ctx, gitDir, "", m.Token, args...)
}

// runRepoURL executes a git command that talks to remote url for repo, using
// TokenForRepo when configured (falling back to Token).
func (m *Manager) runRepoURL(ctx context.Context, gitDir, repo, url string, args ...string) (string, error) {
	tok, err := m.tokenFor(ctx, repo)
	if err != nil {
		return "", err
	}
	return m.runWithToken(ctx, gitDir, url, tok, args...)
}

func (m *Manager) tokenFor(ctx context.Context, repo string) (string, error) {
	if m.TokenForRepo != nil {
		return m.TokenForRepo(ctx, repo)
	}
	return m.Token, nil
}

// runWithToken runs git, exposing tok as an HTTP header only when url is HTTPS.
func (m *Manager) runWithToken(ctx context.Context, gitDir, url, tok string, args ...string) (string, error) {
	// Never run hooks or a filesystem monitor from a repository's own settings.
	args = append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)
	if gitDir != "" {
		args = append([]string{"--git-dir=" + gitDir}, args...)
	}
	cmd := exec.CommandContext(ctx, m.gitBin(), args...)
	cmd.Env = m.envWithToken(url, tok)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := m.redactWithToken(strings.TrimSpace(stderr.String()), tok)
		if len(msg) > maxGitOutput {
			msg = msg[:maxGitOutput] + "..."
		}
		verb := "git"
		if len(args) > 0 {
			verb = "git " + firstVerb(args)
		}
		return "", fmt.Errorf("workspace: %s: %v: %s", verb, err, msg)
	}
	return stdout.String(), nil
}

// env is git's environment: no prompts, and the token as an HTTP header.
func (m *Manager) env(remote string) []string {
	return m.envWithToken(remote, m.Token)
}

func (m *Manager) envWithToken(remote, tok string) []string {
	// The host's global and system git configuration is ignored: a filter,
	// credential helper or lfs setting there would run on a pull request's files
	// with the token in the environment.
	env := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_LFS_SKIP_SMUDGE=1",
	}
	if prefix, ok := httpsPrefix(remote); ok && tok != "" {
		cred := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + tok))
		env = append(env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http."+prefix+".extraHeader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic "+cred)
	}
	return env
}

// httpsPrefix returns "https://host/" for an https URL: the scope git uses to
// send a header to that host only.
func httpsPrefix(remote string) (string, bool) {
	rest, ok := strings.CutPrefix(remote, "https://")
	if !ok {
		return "", false
	}
	host, _, _ := strings.Cut(rest, "/")
	host = host[strings.LastIndex(host, "@")+1:] // drop any user:password@
	if host == "" {
		return "", false
	}
	return "https://" + host + "/", true
}

// redact removes the token from text that comes from git or the filesystem. The
// literal token and the credential header are replaced, which keeps the rest of
// the message readable. Text that still holds a form of the token after that,
// such as a file the engine named after it with a separator in place of the
// underscore, is withheld whole: git echoes a name it cannot read.
func (m *Manager) redact(s string) string {
	return m.redactWithToken(s, m.Token)
}

func (m *Manager) redactWithToken(s, tok string) string {
	var secrets []string
	if tok != "" {
		secrets = append(secrets, tok)
	}
	if m.Token != "" && m.Token != tok {
		secrets = append(secrets, m.Token)
	}
	if len(secrets) == 0 {
		return s
	}
	for _, sec := range secrets {
		cred := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + sec))
		s = strings.ReplaceAll(s, sec, "[redacted]")
		s = strings.ReplaceAll(s, cred, "[redacted]")
	}
	if poster.LeaksText(s, secrets) {
		return "(withheld: it contained a credential)"
	}
	return s
}

// firstVerb returns the git subcommand from args, skipping --git-dir.
func firstVerb(args []string) string {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-c":
			i++ // skip the setting that follows
		case !strings.HasPrefix(args[i], "-"):
			return args[i]
		}
	}
	return args[0]
}

// clearGitLocks removes the *.lock files a killed git process left in a bare
// repository (shallow.lock, index.lock, ref locks). Git refuses every later
// fetch while one exists, so a single restart mid-fetch would otherwise break
// that repository for good. It is safe only because the caller holds the
// single-instance lock: no other reviewd is using the cache.
func clearGitLocks(bare string) error {
	return filepath.WalkDir(bare, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() && strings.HasSuffix(d.Name(), ".lock") {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return nil
	})
}
