// Package app wires the reviewd pieces together from a config: the GitHub
// client, ledger, workspace, reviewer, and poller. The command line is a thin
// layer over it.
package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/lock"
	"github.com/linuxdynasty/reviewd/internal/logguard"
	"github.com/linuxdynasty/reviewd/internal/poller"
	"github.com/linuxdynasty/reviewd/internal/review"
	"github.com/linuxdynasty/reviewd/internal/targets"
	"github.com/linuxdynasty/reviewd/internal/workspace"
)

// refreshEvery is how many polling cycles pass between re-listing the repos of
// an organization.
const refreshEvery = 10

// Options carries the parts of the environment tests replace.
type Options struct {
	// Home is the user's home directory. Empty means os.UserHomeDir.
	Home string
	// Getenv reads an environment variable. Nil means os.Getenv.
	Getenv func(string) string
	// APIBase is the GitHub API URL. Empty means github.com.
	APIBase string
	// RemoteURL returns where to fetch a repository from. Nil means GitHub.
	RemoteURL func(repo string) string
	// LookPath finds an executable. Nil means exec.LookPath.
	LookPath func(string) (string, error)
	// Interval overrides the polling interval. Zero uses the config.
	Interval time.Duration
	// Log receives the daemon's log lines. Nil uses slog.Default.
	Log *slog.Logger
	// DryRun, if set, makes reviews run for real but print what they would post
	// to this writer. Nothing is posted and nothing is recorded.
	DryRun io.Writer
	// OnlyPR, if positive, limits review to the pull request with this number.
	OnlyPR int
	// Rereview reviews heads that already have a review and posts a new one. A
	// head the ledger has a row for keeps that row; a head with none gets one.
	// For a one-off run only.
	Rereview bool
}

func (o Options) withDefaults() Options {
	if o.Home == "" {
		o.Home, _ = os.UserHomeDir()
	}
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.APIBase == "" {
		o.APIBase = github.DefaultBaseURL
	}
	if o.LookPath == nil {
		o.LookPath = exec.LookPath
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	return o
}

// App is a configured reviewd.
type App struct {
	cfg      *config.Config
	opts     Options
	stateDir string
	client   *github.Client
	ledger   *ledger.Ledger
	ws       *workspace.Manager
	poller   *poller.Poller
	hb       *heartbeat
}

// New builds an App. It checks the GitHub credentials (App JWT or personal
// access token) and github_user when set, and opens the ledger, but starts no
// work.
func New(ctx context.Context, cfg *config.Config, o Options) (*App, error) {
	o = o.withDefaults()
	var (
		client         *github.Client
		login          string
		wsToken        string
		wsTokenForRepo func(context.Context, string) (string, error)
		staticSecrets  []string
		secretsForRepo func(context.Context, string) []string
	)
	if cfg.UsesGitHubApp() {
		appAuth, pemSecret, err := resolveAppAuth(cfg, o)
		if err != nil {
			return nil, err
		}
		// Register the App private key body as a fixed (never-evicted) secret
		// before any logging or posting, and append minted installation tokens
		// dynamically via OnToken.
		guard := logguard.New(o.Log.Handler(), []string{pemSecret})
		o.Log = slog.New(guard)
		appAuth.OnToken = guard.AddSecret
		slug, err := appAuth.VerifyApp(ctx)
		if err != nil {
			return nil, fmt.Errorf("check GitHub App: %w", err)
		}
		if want := cfg.Defaults.GitHubUser; want != "" && !matchesAppUser(want, slug) {
			return nil, fmt.Errorf("GitHub App %d has slug %q, but github_user is %q", cfg.Defaults.GitHubAppID, slug, want)
		}
		login = slug + "[bot]"
		client = github.NewWithTokenSource(o.APIBase, appAuth, nil)
		wsTokenForRepo = func(ctx context.Context, repo string) (string, error) {
			owner, _, _ := strings.Cut(repo, "/")
			return appAuth.TokenForOwner(ctx, owner)
		}
		secretsForRepo = func(context.Context, string) []string {
			return guard.Secrets()
		}
	} else {
		token, err := resolveToken(cfg, o)
		if err != nil {
			return nil, err
		}
		// Everything below logs through this handler, which withholds any value that
		// holds the token. The engine's shell can read the token file, so text it
		// controls (paths, errors, findings) can carry it into any log call.
		o.Log = slog.New(logguard.New(o.Log.Handler(), []string{token}))
		client = github.New(o.APIBase, token, nil)
		login, err = client.Viewer(ctx)
		if err != nil {
			return nil, fmt.Errorf("check GitHub token: %w", err)
		}
		if want := cfg.Defaults.GitHubUser; want != "" && !strings.EqualFold(want, login) {
			return nil, fmt.Errorf("the token in %s belongs to %q, but github_user is %q", cfg.Defaults.TokenEnv, login, want)
		}
		wsToken = token
		staticSecrets = []string{token}
	}

	stateDir := cfg.StateDirPath(o.Home)
	if err := checkStateDir(stateDir, o.Home); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create state directory: %w", err)
	}
	led, err := ledger.Open(filepath.Join(stateDir, "ledger.db"))
	if err != nil {
		return nil, err
	}
	// A dry run beside a running daemon must not share git's lock files with it,
	// so it keeps its own clones.
	wsRoot := stateDir
	if o.DryRun != nil {
		wsRoot = filepath.Join(stateDir, "dry-run")
	}
	ws := &workspace.Manager{
		Root: wsRoot, Token: wsToken, TokenForRepo: wsTokenForRepo,
		RemoteURL: o.RemoteURL, Log: o.Log,
	}
	engines := func(name string) (engine.Engine, error) {
		bin, err := lookEngineBinary(o.LookPath, name)
		if err != nil {
			return nil, err
		}
		return engine.New(name, bin)
	}
	var gh review.GitHub = client
	var store poller.Store = led
	var lister poller.PRLister = client
	if o.DryRun != nil {
		gh, store = dryGitHub{GitHub: client, out: o.DryRun}, nullStore{}
	}
	if o.OnlyPR > 0 {
		lister = onlyPR{get: client, number: o.OnlyPR, allowClosed: o.DryRun != nil}
	}
	reviewer := &review.Reviewer{
		GitHub: gh, Workspaces: review.Workspaces{M: ws}, Engines: engines, Self: login,
		Timeout:        time.Duration(cfg.Defaults.ReviewTimeoutMinutes) * time.Minute,
		LoadRepoSkills: cfg.Defaults.LoadRepoSkills, RunChecks: cfg.Defaults.RunChecks, Log: o.Log,
		// A dry run reviews even a head that already has a review; a real run
		// does not post a second one unless a re-review was asked for.
		SkipIfPosted:   o.DryRun == nil && !o.Rereview,
		Secrets:        staticSecrets,
		SecretsForRepo: secretsForRepo,
	}
	a := &App{
		cfg: cfg, opts: o, stateDir: stateDir, client: client, ledger: led, ws: ws,
		hb: &heartbeat{path: filepath.Join(stateDir, "status.json")},
	}
	var statuses poller.StatusPublisher
	if cfg.Defaults.PublishStatus && o.DryRun == nil {
		statuses = client
	}
	var triggers poller.TriggerStore
	if o.DryRun == nil {
		triggers = led
	}
	a.poller = &poller.Poller{
		Lister: lister, Checks: client, Files: client, RepoProof: client, Workflows: client, Comments: client,
		Triggers: triggers, Statuses: statuses, Store: store, Reviewer: reviewer,
		BypassGate:           o.DryRun != nil || o.Rereview || o.OnlyPR > 0,
		Rereview:             o.Rereview,
		SkipDrafts:           cfg.Defaults.SkipDrafts,
		WaitForChecks:        cfg.Defaults.WaitForChecks && o.DryRun == nil && !o.Rereview,
		WaitForChecksTimeout: time.Duration(cfg.Defaults.WaitForChecksTimeoutMinutes) * time.Minute,
		WaitForChecksIgnore:  cfg.Defaults.WaitForChecksIgnore,
		StatusContext:        cfg.Defaults.StatusContext,
		MaxConcurrent:        cfg.Defaults.MaxConcurrentReviews,
		PollConcurrency:      cfg.Defaults.PollConcurrency,
		OnCycle:              a.hb.record, Log: o.Log,
	}
	reviewer.CheckProcs = func() int {
		return review.CheckMaxProcs(runtime.NumCPU(), a.poller.InFlightCount())
	}
	return a, nil
}

// Close releases the ledger.
func (a *App) Close() error { return a.ledger.Close() }

// resolve lists the repositories to poll. A partial failure, such as one
// organization that cannot be listed, is logged and the rest are used.
func (a *App) resolve(ctx context.Context) ([]targets.Resolved, error) {
	repos, err := targets.Resolve(ctx, a.cfg, a.client)
	if err != nil && len(repos) > 0 {
		a.opts.Log.Warn("some targets could not be resolved", "error", err)
		return repos, nil
	}
	return repos, err
}

// Once runs a single polling cycle and returns what it did. Outside a dry run
// it holds the state-directory lock, because a daemon and a one-off run would
// both pass the already-reviewed check and both post.
func (a *App) Once(ctx context.Context) (poller.Stats, error) {
	if a.opts.DryRun == nil {
		lk, err := lock.Acquire(filepath.Join(a.stateDir, "reviewd.lock"))
		if err != nil {
			return poller.Stats{}, err
		}
		defer func() { _ = lk.Release() }()
	}
	repos, err := a.resolve(ctx)
	if err != nil {
		return poller.Stats{}, err
	}
	return a.poller.PollOnce(ctx, repos), nil
}

// Daemon polls until ctx is cancelled. It refuses to start if another daemon
// holds the state directory, and removes workspaces a crash left behind.
func (a *App) Daemon(ctx context.Context) error {
	lk, err := lock.Acquire(filepath.Join(a.stateDir, "reviewd.lock"))
	if err != nil {
		return err
	}
	defer func() { _ = lk.Release() }()
	if err := a.ws.Sweep(); err != nil {
		return err
	}
	a.hb.start()
	interval := a.opts.Interval
	if interval == 0 {
		interval = time.Duration(a.cfg.Defaults.PollSeconds) * time.Second
	}
	a.opts.Log.Info("reviewd started", "state_dir", a.stateDir, "poll", interval.String(),
		"poll_concurrency", a.cfg.Defaults.PollConcurrency,
		"max_concurrent_reviews", a.cfg.Defaults.MaxConcurrentReviews)
	a.poller.Run(ctx, a.resolve, interval, refreshEvery)
	a.opts.Log.Info("reviewd stopped")
	return nil
}

// checkStateDir refuses a state directory that is, or contains, the home
// directory. reviewd keeps clones, workspaces and logs there and removes
// stale workspaces on start, so it must be a directory of its own.
func checkStateDir(stateDir, home string) error {
	s, h := filepath.Clean(stateDir), filepath.Clean(home)
	if s == "/" || strings.HasPrefix(h+string(filepath.Separator), s+string(filepath.Separator)) {
		return fmt.Errorf("state_dir %s is, or contains, the home directory; use a dedicated directory such as ~/.local/state/reviewd", stateDir)
	}
	return nil
}
