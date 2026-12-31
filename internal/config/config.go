// Package config loads and validates the reviewd TOML configuration.
//
// The parser is strict: an unknown key is an error, so a typo such as
// "exlcude" cannot silently widen what gets reviewed. Secrets never live in
// the file. The GitHub token is read from the environment variable named by
// Defaults.TokenEnv, and a literal "token" key is rejected as an unknown key.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// MinPollSeconds is the fastest allowed polling interval. It protects the
// GitHub API rate limit when many repos are watched.
const MinPollSeconds = 10

// MaxConcurrentReviewsLimit is the highest allowed review concurrency. Each
// review runs an engine process against its own worktree, so the cap keeps a
// typo from starting dozens of them.
const MaxConcurrentReviewsLimit = 16

// DefaultPollConcurrency is the default number of repositories whose open pull
// requests are listed concurrently in a polling cycle.
const DefaultPollConcurrency = 8

// MaxPollConcurrencyLimit is the highest allowed repository-listing concurrency.
// Polling repositories in parallel speeds up multi-repo org cycles while
// keeping GitHub secondary rate-limit bursts bounded.
const MaxPollConcurrencyLimit = 16

// MaxReviewTimeoutMinutes is the longest allowed engine run.
const MaxReviewTimeoutMinutes = 240

// Config is the parsed reviewd configuration.
type Config struct {
	Defaults Defaults `toml:"defaults"`
	Targets  []Target `toml:"targets"`
}

// Defaults holds settings that apply to every target unless the target
// overrides them.
type Defaults struct {
	// PollSeconds is the pause between polling cycles.
	PollSeconds int `toml:"poll_seconds"`
	// MaxConcurrentReviews caps how many reviews run at the same time across
	// all targets. 1 reviews one pull request at a time.
	MaxConcurrentReviews int `toml:"max_concurrent_reviews"`
	// PollConcurrency caps how many repositories have their open pull requests
	// listed concurrently in a polling cycle. Default is 8 (range 1-16);
	// lowering it to 1 restores serial polling if GitHub secondary rate limits
	// occur.
	PollConcurrency int `toml:"poll_concurrency"`
	// Engine names the reviewer engine adapter, for example "muse".
	Engine string `toml:"engine"`
	// Model is the engine-specific model id. Empty means the engine default.
	Model string `toml:"model"`
	// ReasoningEffort selects the reasoning effort level passed to engines with
	// a standalone effort flag (muse, codex, claude, pi, agy). Empty means the
	// engine default ("high"; omitted for agy so model slugs encoding effort do
	// not conflict).
	ReasoningEffort string `toml:"reasoning_effort"`
	// SkipDrafts leaves draft pull requests unreviewed.
	SkipDrafts bool `toml:"skip_drafts"`
	// WaitForChecks defers reviewing a head while GitHub reports pending CI
	// check runs on it, up to WaitForChecksTimeoutMinutes, so reviews see
	// completed CI evidence instead of flagging pending lanes as proof gaps.
	WaitForChecks bool `toml:"wait_for_checks"`
	// WaitForChecksTimeoutMinutes bounds how long reviewd waits for pending CI
	// checks on one head before reviewing anyway.
	WaitForChecksTimeoutMinutes int `toml:"wait_for_checks_timeout_minutes"`
	// WaitForChecksIgnore lists case-insensitive check-run patterns to ignore
	// while waiting for pending CI checks, matching exact names, " / " job
	// suffixes (e.g. "workflow / job"), or globs (*, ?, [), so slow non-proof
	// tail jobs do not delay reviews.
	WaitForChecksIgnore []string `toml:"wait_for_checks_ignore"`
	// WaitForChecksScope controls which pending CI check runs WaitForChecks
	// waits for: "all" (every non-ignored check run, default) or "proof" (only
	// check runs matching the PR's computed proof requirements).
	WaitForChecksScope string `toml:"wait_for_checks_scope"`
	// AutoReviewAuthors controls which PR authors receive automatic reviews
	// without waiting for an explicit maintainer trigger. When unset (nil),
	// every PR author auto-reviews (backwards-compatible default). When set,
	// entries may be GitHub logins or role tokens (@owner, @member,
	// @collaborator); an explicit empty list [] requires a trigger on every PR.
	AutoReviewAuthors *[]string `toml:"auto_review_authors"`
	// ExternalPRTrigger selects how PRs from authors outside
	// AutoReviewAuthors are triggered: "comment" (always wait for a maintainer
	// `/reviewd` comment) or "ci_or_comment" (run once workflow approval and CI
	// complete on repos with CI, falling back to `/reviewd` when no CI check
	// runs exist). Defaults to "comment".
	ExternalPRTrigger string `toml:"external_pr_trigger"`
	// TriggerAuthors lists who may trigger a gated PR via a `/reviewd` comment.
	// When unset (nil), defaults to ["@owner", "@member", "@collaborator"].
	TriggerAuthors *[]string `toml:"trigger_authors"`
	// PublishStatus publishes a GitHub commit status ("pending", "success",
	// "failure", "error") on each PR head so agents and branch checks can wait
	// for reviewd instead of merging before a review lands.
	PublishStatus bool `toml:"publish_status"`
	// StatusContext names the GitHub commit status context published when
	// PublishStatus is true. Default is "reviewd".
	StatusContext string `toml:"status_context"`
	// LoadRepoSkills lets the engine use the repository's own rules and skills
	// (AGENTS.md, .agents/). They are copied from the base branch, never from
	// the pull request, so an author cannot rewrite how their own change is
	// reviewed.
	LoadRepoSkills bool `toml:"load_repo_skills"`
	// RunChecks lets the engine run a pull request's own tests and build. That
	// executes code the author wrote, and how it is confined depends on the
	// engine. muse's sandbox blocks writes outside the workspace and /tmp and
	// closes the network; codex runs in its read-only sandbox; agy runs in its
	// OS terminal sandbox with outbound URLs denied; cursor is started with its
	// sandbox enabled, but reviewd sets no network policy for it. claude,
	// opencode and pi are not sandboxed by reviewd: the code runs with the
	// daemon user's files and network, and the prompt's limits are only
	// instructions. Even sandboxed code can read files, so it is off unless you
	// choose it for repositories whose authors you trust.
	RunChecks bool `toml:"run_checks"`
	// GitHubUser is the login the token must resolve to at startup. Empty
	// disables the check.
	GitHubUser string `toml:"github_user"`
	// TokenEnv is the name of the environment variable holding the GitHub
	// token. The token itself never appears in the config file.
	TokenEnv string `toml:"token_env"`
	// TokenFile is a file holding the GitHub token, used when the environment
	// variable named by TokenEnv is empty. It lets a service that does not
	// inherit a shell environment authenticate without the token appearing in a
	// unit file or in this config. It is absolute or starts with "~/".
	TokenFile string `toml:"token_file"`
	// GitHubAppID is the numeric ID of a GitHub App used to authenticate via
	// RS256 JWT and short-lived per-owner installation tokens. Must be set
	// together with GitHubAppPrivateKeyFile. When zero, personal access token
	// authentication (TokenEnv / TokenFile) is used.
	GitHubAppID int64 `toml:"github_app_id"`
	// GitHubAppPrivateKeyFile is the path to the PEM-encoded RSA private key
	// for GitHubAppID. Must be set together with GitHubAppID, and must be
	// absolute or start with "~/".
	GitHubAppPrivateKeyFile string `toml:"github_app_private_key_file"`
	// ReviewTimeoutMinutes bounds one engine run.
	ReviewTimeoutMinutes int `toml:"review_timeout_minutes"`
	// StateDir holds the ledger, clones, and logs. It is absolute or starts
	// with "~/".
	StateDir string `toml:"state_dir"`
}

// Target selects what to review: exactly one of Org or Repo.
type Target struct {
	// Org selects every non-archived repository in the organization.
	Org string `toml:"org"`
	// Repo selects one repository as "owner/name".
	Repo string `toml:"repo"`
	// Exclude lists repository names to skip. It applies to Org targets only.
	Exclude []string `toml:"exclude"`
	// Engine overrides Defaults.Engine for this target.
	Engine string `toml:"engine"`
	// Model overrides Defaults.Model for this target.
	Model string `toml:"model"`
	// ReasoningEffort overrides Defaults.ReasoningEffort for this target when
	// non-empty.
	ReasoningEffort string `toml:"reasoning_effort"`
	// AutoReviewAuthors overrides Defaults.AutoReviewAuthors for this target
	// when non-nil (an explicit [] forces manual triggers on this target).
	AutoReviewAuthors *[]string `toml:"auto_review_authors"`
	// ExternalPRTrigger overrides Defaults.ExternalPRTrigger when non-empty.
	ExternalPRTrigger string `toml:"external_pr_trigger"`
	// TriggerAuthors overrides Defaults.TriggerAuthors when non-nil.
	TriggerAuthors *[]string `toml:"trigger_authors"`
	// WaitForChecksScope overrides Defaults.WaitForChecksScope when non-empty.
	WaitForChecksScope string `toml:"wait_for_checks_scope"`
	// ProofRules add proof requirements for this target's repositories, on
	// top of the built-in ones and the repository's own .reviewd.toml. A rule
	// here replaces a .reviewd.toml rule with the same id; none can replace a
	// built-in requirement.
	ProofRules []proofreq.Rule `toml:"proof_rules"`
}

// Effective is a target with its engine, model, and PR-trigger policy resolved
// against the defaults.
type Effective struct {
	Target             Target
	Engine             string
	Model              string
	ReasoningEffort    string
	AutoReviewGated    bool
	AutoReviewAuthors  []string
	ExternalPRTrigger  string
	TriggerAuthors     []string
	WaitForChecksScope string
	ProofRules         []proofreq.Rule
}

func defaults() Config {
	return Config{Defaults: Defaults{
		PollSeconds:                 90,
		MaxConcurrentReviews:        1,
		PollConcurrency:             DefaultPollConcurrency,
		Engine:                      "muse",
		SkipDrafts:                  true,
		WaitForChecks:               true,
		WaitForChecksTimeoutMinutes: 30,
		WaitForChecksScope:          WaitForChecksScopeAll,
		ExternalPRTrigger:           ExternalPRTriggerComment,
		StatusContext:               "reviewd",
		LoadRepoSkills:              true,
		TokenEnv:                    "GH_TOKEN",
		ReviewTimeoutMinutes:        30,
		StateDir:                    "~/.local/state/reviewd",
	}}
}

// Load reads and validates the config file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// Parse decodes and validates TOML config data. Unknown keys are an error.
func Parse(data []byte) (*Config, error) {
	cfg := defaults()
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		var strict *toml.StrictMissingError
		if errors.As(err, &strict) {
			return nil, fmt.Errorf("unknown config key:\n%s", strict.String())
		}
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Effective resolves a target's engine, model, and PR-trigger policy against
// the defaults.
func (c *Config) Effective(t Target) Effective {
	e := Effective{
		Target:             t,
		Engine:             c.Defaults.Engine,
		Model:              c.Defaults.Model,
		ReasoningEffort:    c.Defaults.ReasoningEffort,
		ExternalPRTrigger:  c.Defaults.ExternalPRTrigger,
		WaitForChecksScope: c.Defaults.WaitForChecksScope,
		ProofRules:         slices.Clone(t.ProofRules),
	}
	if e.ExternalPRTrigger == "" {
		e.ExternalPRTrigger = ExternalPRTriggerComment
	}
	if e.WaitForChecksScope == "" {
		e.WaitForChecksScope = WaitForChecksScopeAll
	}
	if t.Engine != "" {
		e.Engine = t.Engine
	}
	if t.Model != "" {
		e.Model = t.Model
	}
	if t.ReasoningEffort != "" {
		e.ReasoningEffort = t.ReasoningEffort
	}
	if t.ExternalPRTrigger != "" {
		e.ExternalPRTrigger = t.ExternalPRTrigger
	}
	if t.WaitForChecksScope != "" {
		e.WaitForChecksScope = t.WaitForChecksScope
	}
	if t.AutoReviewAuthors != nil {
		e.AutoReviewGated = true
		e.AutoReviewAuthors = cloneStrings(*t.AutoReviewAuthors)
	} else if c.Defaults.AutoReviewAuthors != nil {
		e.AutoReviewGated = true
		e.AutoReviewAuthors = cloneStrings(*c.Defaults.AutoReviewAuthors)
	}
	switch {
	case t.TriggerAuthors != nil:
		e.TriggerAuthors = cloneStrings(*t.TriggerAuthors)
	case c.Defaults.TriggerAuthors != nil:
		e.TriggerAuthors = cloneStrings(*c.Defaults.TriggerAuthors)
	default:
		e.TriggerAuthors = cloneStrings(DefaultTriggerAuthors)
	}
	return e
}

func (c *Config) validate() error {
	if c.Defaults.PollSeconds < MinPollSeconds {
		return fmt.Errorf("poll_seconds = %d, must be at least %d", c.Defaults.PollSeconds, MinPollSeconds)
	}
	if n := c.Defaults.MaxConcurrentReviews; n < 1 || n > MaxConcurrentReviewsLimit {
		return fmt.Errorf("max_concurrent_reviews = %d, must be between 1 and %d", n, MaxConcurrentReviewsLimit)
	}
	if n := c.Defaults.PollConcurrency; n < 1 || n > MaxPollConcurrencyLimit {
		return fmt.Errorf("poll_concurrency = %d, must be between 1 and %d", n, MaxPollConcurrencyLimit)
	}
	if n := c.Defaults.ReviewTimeoutMinutes; n < 1 || n > MaxReviewTimeoutMinutes {
		return fmt.Errorf("review_timeout_minutes = %d, must be between 1 and %d", n, MaxReviewTimeoutMinutes)
	}
	if n := c.Defaults.WaitForChecksTimeoutMinutes; n < 1 || n > MaxReviewTimeoutMinutes {
		return fmt.Errorf("wait_for_checks_timeout_minutes = %d, must be between 1 and %d", n, MaxReviewTimeoutMinutes)
	}
	for i, pat := range c.Defaults.WaitForChecksIgnore {
		if strings.TrimSpace(pat) == "" {
			return fmt.Errorf("wait_for_checks_ignore[%d] must not be empty", i)
		}
	}
	if err := validateWaitForChecksScope("defaults.wait_for_checks_scope", c.Defaults.WaitForChecksScope, false); err != nil {
		return err
	}
	if err := validateReasoningEffort("defaults.reasoning_effort", c.Defaults.ReasoningEffort); err != nil {
		return err
	}
	if err := validateAuthorList("defaults.auto_review_authors", c.Defaults.AutoReviewAuthors); err != nil {
		return err
	}
	if err := validateAuthorList("defaults.trigger_authors", c.Defaults.TriggerAuthors); err != nil {
		return err
	}
	if err := validateExternalPRTrigger("defaults.external_pr_trigger", c.Defaults.ExternalPRTrigger, false); err != nil {
		return err
	}
	if ctxName := c.Defaults.StatusContext; strings.TrimSpace(ctxName) == "" || strings.ContainsAny(ctxName, " \t\r\n") {
		return fmt.Errorf("status_context = %q, must be non-empty without whitespace", ctxName)
	}
	if d := c.Defaults.StateDir; (!strings.HasPrefix(d, "~/") && !filepath.IsAbs(d)) || filepath.Clean(strings.TrimPrefix(d, "~")) == "/" || filepath.Clean(d) == "/" {
		return fmt.Errorf("state_dir = %q, must be a dedicated directory: absolute or starting with ~/, and neither the home directory nor the root", d)
	}
	if d := c.Defaults.TokenFile; d != "" && d != "~" && !strings.HasPrefix(d, "~/") && !filepath.IsAbs(d) {
		return fmt.Errorf("token_file = %q, must be an absolute path or start with ~/", d)
	}
	if c.Defaults.GitHubAppID < 0 {
		return fmt.Errorf("github_app_id = %d, must not be negative", c.Defaults.GitHubAppID)
	}
	hasAppID := c.Defaults.GitHubAppID > 0
	hasKeyFile := strings.TrimSpace(c.Defaults.GitHubAppPrivateKeyFile) != ""
	if hasAppID != hasKeyFile {
		return errors.New("github_app_id and github_app_private_key_file must be set together")
	}
	if d := c.Defaults.GitHubAppPrivateKeyFile; d != "" && (!strings.HasPrefix(d, "~/") && !filepath.IsAbs(d)) {
		return fmt.Errorf("github_app_private_key_file = %q, must be an absolute path or start with ~/", d)
	}
	if strings.TrimSpace(c.Defaults.Engine) == "" {
		return errors.New("defaults.engine must not be empty")
	}
	if len(c.Targets) == 0 {
		return errors.New("config needs at least one target")
	}
	seen := make(map[string]bool, len(c.Targets))
	for i, t := range c.Targets {
		key, err := t.validate()
		if err != nil {
			return fmt.Errorf("targets[%d]: %w", i, err)
		}
		if seen[key] {
			return fmt.Errorf("targets[%d]: duplicate target %q", i, key)
		}
		seen[key] = true
	}
	return nil
}

// validate checks one target and returns its case-folded identity key.
func (t Target) validate() (string, error) {
	if err := validateAuthorList("auto_review_authors", t.AutoReviewAuthors); err != nil {
		return "", err
	}
	if err := validateAuthorList("trigger_authors", t.TriggerAuthors); err != nil {
		return "", err
	}
	if err := validateExternalPRTrigger("external_pr_trigger", t.ExternalPRTrigger, true); err != nil {
		return "", err
	}
	if err := validateWaitForChecksScope("wait_for_checks_scope", t.WaitForChecksScope, true); err != nil {
		return "", err
	}
	if err := validateReasoningEffort("reasoning_effort", t.ReasoningEffort); err != nil {
		return "", err
	}
	if _, err := proofreq.Compile(t.ProofRules, proofreq.SourceOperator); err != nil {
		return "", err
	}
	hasOrg, hasRepo := t.Org != "", t.Repo != ""
	if hasOrg == hasRepo {
		return "", errors.New("set exactly one of org or repo")
	}
	if hasOrg {
		if strings.ContainsAny(t.Org, "/ \t") {
			return "", fmt.Errorf("org %q must be a bare organization name", t.Org)
		}
		return "org:" + strings.ToLower(t.Org), nil
	}
	if len(t.Exclude) > 0 {
		return "", errors.New("exclude only applies to org targets")
	}
	owner, name, ok := strings.Cut(t.Repo, "/")
	if !ok || owner == "" || name == "" || strings.ContainsAny(t.Repo, " \t") || strings.Contains(name, "/") {
		return "", fmt.Errorf("repo %q must be in the form owner/name", t.Repo)
	}
	return "repo:" + strings.ToLower(t.Repo), nil
}

// StateDirPath returns the state directory with a leading "~" expanded to home.
func (c *Config) StateDirPath(home string) string {
	d := c.Defaults.StateDir
	switch {
	case d == "~":
		return home
	case strings.HasPrefix(d, "~/"):
		return filepath.Join(home, d[2:])
	}
	return d
}

// TokenFilePath returns token_file with a leading "~" expanded to home, or ""
// when none is configured.
func (c *Config) TokenFilePath(home string) string {
	d := c.Defaults.TokenFile
	switch {
	case d == "":
		return ""
	case d == "~":
		return home
	case strings.HasPrefix(d, "~/"):
		return filepath.Join(home, d[2:])
	}
	return d
}

// UsesGitHubApp reports whether the configuration authenticates as a GitHub App
// rather than with a personal access token.
func (c *Config) UsesGitHubApp() bool {
	return c.Defaults.GitHubAppID > 0
}

// GitHubAppPrivateKeyPath returns github_app_private_key_file with a leading
// "~" expanded to home, or "" when none is configured.
func (c *Config) GitHubAppPrivateKeyPath(home string) string {
	d := c.Defaults.GitHubAppPrivateKeyFile
	switch {
	case d == "":
		return ""
	case d == "~":
		return home
	case strings.HasPrefix(d, "~/"):
		return filepath.Join(home, d[2:])
	}
	return d
}
