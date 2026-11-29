package app

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/targets"
)

// Check is one line of the validate report.
type Check struct {
	Name   string
	OK     bool
	Detail string
}

// Report is the result of Validate.
type Report struct{ Checks []Check }

// OK reports whether every check passed.
func (r Report) OK() bool {
	for _, c := range r.Checks {
		if !c.OK {
			return false
		}
	}
	return true
}

// String renders the report, one check per line.
func (r Report) String() string {
	var b strings.Builder
	for _, c := range r.Checks {
		mark := "ok  "
		if !c.OK {
			mark = "FAIL"
		}
		fmt.Fprintf(&b, "%s  %s: %s\n", mark, c.Name, c.Detail)
	}
	return b.String()
}

func (r *Report) add(name string, err error, okDetail string) bool {
	if err != nil {
		r.Checks = append(r.Checks, Check{Name: name, Detail: err.Error()})
		return false
	}
	r.Checks = append(r.Checks, Check{Name: name, OK: true, Detail: okDetail})
	return true
}

// Validate checks that this machine can run reviewd with cfg: the token works
// and belongs to the right account, git and rg are installed, every engine in
// use is available, the state directory is writable, and the targets resolve.
// It posts nothing and never prints the token.
func Validate(ctx context.Context, cfg *config.Config, o Options) Report {
	o = o.withDefaults()
	var r Report

	for _, tool := range []string{"git", "rg"} {
		path, err := o.LookPath(tool)
		if err != nil {
			err = fmt.Errorf("%s is not on PATH (the engine needs it)", tool)
		}
		r.add("tool "+tool, err, path)
	}

	for _, name := range enginesInUse(cfg) {
		if _, err := engine.New(name, ""); err != nil {
			r.add("engine "+name, err, "")
			continue
		}
		if bins := engine.Binaries(name); len(bins) > 0 {
			path, err := lookEngineBinary(o.LookPath, name)
			r.add("engine "+name, err, path)
			continue
		}
		r.add("engine "+name, nil, "available")
	}

	stateDir := cfg.StateDirPath(o.Home)
	err := os.MkdirAll(stateDir, 0o700)
	if err == nil {
		var f *os.File
		if f, err = os.CreateTemp(stateDir, ".validate-*"); err == nil {
			f.Close()
			os.Remove(f.Name())
		}
	}
	r.add("state directory", err, stateDir+" is writable")

	var client *github.Client
	if cfg.UsesGitHubApp() {
		appAuth, _, err := resolveAppAuth(cfg, o)
		if err != nil {
			r.add("GitHub App", err, "")
			return r
		}
		slug, err := appAuth.VerifyApp(ctx)
		if err == nil && cfg.Defaults.GitHubUser != "" && !matchesAppUser(cfg.Defaults.GitHubUser, slug) {
			err = fmt.Errorf("GitHub App %d has slug %q, but github_user is %q", cfg.Defaults.GitHubAppID, slug, cfg.Defaults.GitHubUser)
		}
		if !r.add("GitHub App", err, fmt.Sprintf("%s (id %d)", slug, cfg.Defaults.GitHubAppID)) {
			return r
		}
		allInstalled := true
		for _, owner := range targetOwners(cfg) {
			_, ierr := appAuth.TokenForOwner(ctx, owner)
			if !r.add("GitHub App installation ("+owner+")", ierr, "installed") {
				allInstalled = false
			}
		}
		if !allInstalled {
			return r
		}
		client = github.NewWithTokenSource(o.APIBase, appAuth, nil)
	} else {
		token, err := resolveToken(cfg, o)
		if err != nil {
			r.add("GitHub token", err, "")
			return r
		}
		client = github.New(o.APIBase, token, nil)
		login, err := client.Viewer(ctx)
		if err == nil && cfg.Defaults.GitHubUser != "" && !strings.EqualFold(cfg.Defaults.GitHubUser, login) {
			err = fmt.Errorf("the token belongs to %q, but github_user is %q", login, cfg.Defaults.GitHubUser)
		}
		if !r.add("GitHub token", err, "authenticates as "+login) {
			return r
		}
	}

	repos, err := targets.Resolve(ctx, cfg, client)
	if err == nil && len(repos) == 0 {
		err = fmt.Errorf("the targets matched no repositories")
	}
	r.add("targets", err, fmt.Sprintf("%d repositories", len(repos)))
	return r
}

// enginesInUse lists the distinct engines named by the defaults and targets.
func enginesInUse(cfg *config.Config) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range cfg.Targets {
		name := cfg.Effective(t).Engine
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// lookEngineBinary resolves the CLI binary for engine name using lookPath.
// Built-in engines with no external binary return ("", nil).
func lookEngineBinary(lookPath func(string) (string, error), name string) (string, error) {
	bins := engine.Binaries(name)
	if len(bins) == 0 {
		return "", nil
	}
	var lastErr error
	for _, b := range bins {
		path, err := lookPath(b)
		if err == nil {
			return path, nil
		}
		lastErr = err
	}
	return "", fmt.Errorf("%s is not installed or not on PATH (tried %s): %w", name, strings.Join(bins, ", "), lastErr)
}
