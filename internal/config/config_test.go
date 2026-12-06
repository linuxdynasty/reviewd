package config

import (
	"fmt"
	"strings"
	"testing"
)

const minimalOrg = `
[[targets]]
org = "eshu-hq"
`

func TestParseAppliesDefaults(t *testing.T) {
	cfg, err := Parse([]byte(minimalOrg))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	d := cfg.Defaults
	if d.PollSeconds != 90 {
		t.Errorf("PollSeconds = %d, want 90", d.PollSeconds)
	}
	if d.Engine != "muse" {
		t.Errorf("Engine = %q, want muse", d.Engine)
	}
	if !d.SkipDrafts {
		t.Error("SkipDrafts = false, want true")
	}
	if !d.WaitForChecks {
		t.Error("WaitForChecks = false, want true")
	}
	if d.WaitForChecksTimeoutMinutes != 30 {
		t.Errorf("WaitForChecksTimeoutMinutes = %d, want 30", d.WaitForChecksTimeoutMinutes)
	}
	if d.TokenEnv != "GH_TOKEN" {
		t.Errorf("TokenEnv = %q, want GH_TOKEN", d.TokenEnv)
	}
	if d.MaxConcurrentReviews != 1 {
		t.Errorf("MaxConcurrentReviews = %d, want 1 (serial unless the operator opts in)", d.MaxConcurrentReviews)
	}
	if d.PollConcurrency != 8 {
		t.Errorf("PollConcurrency = %d, want 8", d.PollConcurrency)
	}
}

func TestParseReadsPollConcurrency(t *testing.T) {
	for _, want := range []int{1, 4, 16} {
		cfg, err := Parse([]byte(fmt.Sprintf("[defaults]\npoll_concurrency = %d\n%s", want, minimalOrg)))
		if err != nil {
			t.Fatalf("Parse(poll_concurrency=%d) error = %v", want, err)
		}
		if cfg.Defaults.PollConcurrency != want {
			t.Errorf("PollConcurrency = %d, want %d", cfg.Defaults.PollConcurrency, want)
		}
	}
}

func TestParseReadsConcurrencyCap(t *testing.T) {
	cfg, err := Parse([]byte("[defaults]\nmax_concurrent_reviews = 4\n" + minimalOrg))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if cfg.Defaults.MaxConcurrentReviews != 4 {
		t.Errorf("MaxConcurrentReviews = %d, want 4", cfg.Defaults.MaxConcurrentReviews)
	}
	if _, err := Parse([]byte("[defaults]\nmax_concurrent_reviews = 16\n" + minimalOrg)); err != nil {
		t.Errorf("Parse() rejected the maximum allowed cap of %d: %v", MaxConcurrentReviewsLimit, err)
	}
}

func TestParseReadsFullConfig(t *testing.T) {
	src := `
[defaults]
poll_seconds = 120
engine = "muse"
model = "muse-spark-1.3-contributor"
skip_drafts = false
github_user = "linuxdynasty"
token_env = "REVIEWD_TOKEN"

[[targets]]
org = "eshu-hq"
exclude = ["archive-me"]

[[targets]]
repo = "linuxdynasty/fleetboard"
engine = "claude"
`
	cfg, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if cfg.Defaults.PollSeconds != 120 || cfg.Defaults.SkipDrafts {
		t.Errorf("defaults not read: %+v", cfg.Defaults)
	}
	if cfg.Defaults.GitHubUser != "linuxdynasty" || cfg.Defaults.TokenEnv != "REVIEWD_TOKEN" {
		t.Errorf("identity fields not read: %+v", cfg.Defaults)
	}
	if len(cfg.Targets) != 2 {
		t.Fatalf("len(Targets) = %d, want 2", len(cfg.Targets))
	}
	if got := cfg.Targets[0].Exclude; len(got) != 1 || got[0] != "archive-me" {
		t.Errorf("Exclude = %v, want [archive-me]", got)
	}
}

func TestParseRejectsBadConfig(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		wantErr string
	}{
		{"unknown top-level key", minimalOrg + "\nsurprise = 1\n", "surprise"},
		{"typo in target key", "[[targets]]\norg = \"a\"\nexlcude = [\"b\"]\n", "exlcude"},
		{"literal token is an unknown key", "[defaults]\ntoken = \"ghp_secret\"\n" + minimalOrg, "token"},
		{"no targets", "[defaults]\nengine = \"muse\"\n", "at least one target"},
		{"org and repo together", "[[targets]]\norg = \"a\"\nrepo = \"a/b\"\n", "exactly one"},
		{"neither org nor repo", "[[targets]]\nengine = \"muse\"\n", "exactly one"},
		{"repo missing owner", "[[targets]]\nrepo = \"fleetboard\"\n", "owner/name"},
		{"repo with extra slash", "[[targets]]\nrepo = \"a/b/c\"\n", "owner/name"},
		{"exclude on a repo target", "[[targets]]\nrepo = \"a/b\"\nexclude = [\"c\"]\n", "exclude"},
		{"poll too fast", "[defaults]\npoll_seconds = 5\n" + minimalOrg, "poll_seconds"},
		{"zero concurrent reviews", "[defaults]\nmax_concurrent_reviews = 0\n" + minimalOrg, "max_concurrent_reviews"},
		{"negative concurrent reviews", "[defaults]\nmax_concurrent_reviews = -2\n" + minimalOrg, "max_concurrent_reviews"},
		{"zero timeout", "[defaults]\nreview_timeout_minutes = 0\n" + minimalOrg, "review_timeout_minutes"},
		{"huge timeout", "[defaults]\nreview_timeout_minutes = 241\n" + minimalOrg, "review_timeout_minutes"},
		{"state dir is the home directory", "[defaults]\nstate_dir = \"~\"\n" + minimalOrg, "state_dir"},
		{"state dir is the root", "[defaults]\nstate_dir = \"/\"\n" + minimalOrg, "state_dir"},
		{"state dir tilde slash only", "[defaults]\nstate_dir = \"~/\"\n" + minimalOrg, "state_dir"},
		{"relative state dir", "[defaults]\nstate_dir = \"state\"\n" + minimalOrg, "state_dir"},
		{"too many concurrent reviews", "[defaults]\nmax_concurrent_reviews = 17\n" + minimalOrg, "max_concurrent_reviews"},
		{"zero poll concurrency", "[defaults]\npoll_concurrency = 0\n" + minimalOrg, "poll_concurrency"},
		{"negative poll concurrency", "[defaults]\npoll_concurrency = -1\n" + minimalOrg, "poll_concurrency"},
		{"too high poll concurrency", "[defaults]\npoll_concurrency = 17\n" + minimalOrg, "poll_concurrency"},
		{"typo in poll_concurrency key", "[defaults]\npoll_concurreny = 4\n" + minimalOrg, "poll_concurreny"},
		{"duplicate targets", "[[targets]]\norg = \"a\"\n[[targets]]\norg = \"a\"\n", "duplicate"},
		{"empty engine", "[defaults]\nengine = \"\"\n" + minimalOrg, "engine"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.src))
			if err == nil {
				t.Fatalf("Parse() succeeded, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Parse() error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestEffectiveInheritsAndOverrides(t *testing.T) {
	src := `
[defaults]
engine = "muse"
model = "model-a"

[[targets]]
org = "eshu-hq"

[[targets]]
repo = "linuxdynasty/fleetboard"
engine = "claude"
model = "model-b"
`
	cfg, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	inherit := cfg.Effective(cfg.Targets[0])
	if inherit.Engine != "muse" || inherit.Model != "model-a" {
		t.Errorf("inherited = %+v, want muse/model-a", inherit)
	}
	override := cfg.Effective(cfg.Targets[1])
	if override.Engine != "claude" || override.Model != "model-b" {
		t.Errorf("overridden = %+v, want claude/model-b", override)
	}
}

func TestTimeoutAndStateDirDefaults(t *testing.T) {
	cfg, err := Parse([]byte(minimalOrg))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Defaults.ReviewTimeoutMinutes != 30 {
		t.Errorf("ReviewTimeoutMinutes = %d, want 30", cfg.Defaults.ReviewTimeoutMinutes)
	}
	if got := cfg.StateDirPath("/home/u"); got != "/home/u/.local/state/reviewd" {
		t.Errorf("StateDirPath() = %q, want the XDG-style default under home", got)
	}
}

func TestStateDirPathExpandsTilde(t *testing.T) {
	cfg, err := Parse([]byte("[defaults]\nstate_dir = \"~/reviews\"\n" + minimalOrg))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.StateDirPath("/home/u"); got != "/home/u/reviews" {
		t.Errorf("StateDirPath() = %q, want ~ expanded", got)
	}
	abs, err := Parse([]byte("[defaults]\nstate_dir = \"/var/lib/reviewd\"\n" + minimalOrg))
	if err != nil {
		t.Fatal(err)
	}
	if got := abs.StateDirPath("/home/u"); got != "/var/lib/reviewd" {
		t.Errorf("StateDirPath() = %q, want the absolute path unchanged", got)
	}
}

func TestLoadRepoSkillsDefaultsOnAndCanBeTurnedOff(t *testing.T) {
	cfg, err := Parse([]byte(minimalOrg))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Defaults.LoadRepoSkills {
		t.Error("LoadRepoSkills = false by default, want true")
	}
	off, err := Parse([]byte("[defaults]\nload_repo_skills = false\n" + minimalOrg))
	if err != nil {
		t.Fatal(err)
	}
	if off.Defaults.LoadRepoSkills {
		t.Error("LoadRepoSkills = true after load_repo_skills = false")
	}
}

func TestTokenFileIsPathOnlyAndDefaultsEmpty(t *testing.T) {
	cfg, err := Parse([]byte(minimalOrg))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Defaults.TokenFile != "" {
		t.Errorf("TokenFile = %q, want empty by default", cfg.Defaults.TokenFile)
	}
	cfg, err = Parse([]byte("[defaults]\ntoken_file = \"~/.config/reviewd/token\"\n" + minimalOrg))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.TokenFilePath("/home/u"); got != "/home/u/.config/reviewd/token" {
		t.Errorf("TokenFilePath() = %q, want ~ expanded", got)
	}
	if _, err := Parse([]byte("[defaults]\ntoken_file = \"relative/token\"\n" + minimalOrg)); err == nil || !strings.Contains(err.Error(), "token_file") {
		t.Errorf("relative token_file: error = %v, want it rejected", err)
	}
}

func TestTheExampleConfigParsesAndShowsEveryDefaultKey(t *testing.T) {
	cfg, err := Load("../../reviewd.example.toml")
	if err != nil {
		t.Fatalf("reviewd.example.toml does not load: %v", err)
	}
	if len(cfg.Targets) != 2 || cfg.Targets[0].Org != "your-org" || cfg.Targets[1].Repo != "your-user/your-repo" {
		t.Errorf("targets = %+v", cfg.Targets)
	}
	// Documentation that is not tested drifts: every key the example sets must
	// mean what the comment says it means.
	d := cfg.Defaults
	if d.PollSeconds != 90 || d.MaxConcurrentReviews != 1 || d.PollConcurrency != 8 || d.Engine != "muse" || !d.SkipDrafts || !d.WaitForChecks ||
		d.WaitForChecksTimeoutMinutes != 30 || d.WaitForChecksScope != WaitForChecksScopeAll || !d.LoadRepoSkills ||
		d.RunChecks || d.ReviewTimeoutMinutes != 30 || d.TokenEnv != "GH_TOKEN" || d.StateDir != "~/.local/state/reviewd" {
		t.Errorf("example defaults = %+v", d)
	}
}

func TestRunChecksIsOffByDefaultAndCanBeTurnedOn(t *testing.T) {
	cfg, err := Parse([]byte(minimalOrg))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Defaults.RunChecks {
		t.Error("RunChecks = true by default: running a pull request's code must be a choice")
	}
	on, err := Parse([]byte("[defaults]\nrun_checks = true\n" + minimalOrg))
	if err != nil {
		t.Fatal(err)
	}
	if !on.Defaults.RunChecks {
		t.Error("RunChecks = false after run_checks = true")
	}
}
