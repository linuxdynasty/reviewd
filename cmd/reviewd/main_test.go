package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/lock"
	"github.com/linuxdynasty/reviewd/internal/service"
)

const token = "ghp_cmd_test_token"

// server is a GitHub API with no open pull requests, which fails the test if
// the command lists organizations it should not.
func server(t *testing.T) *httptest.Server { return serverWith(t, false) }

// serverWith is server, optionally failing the pull request listing.
func serverWith(t *testing.T, failPulls bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failPulls && r.URL.Path == "/repos/o/r/pulls" {
			http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
			return
		}
		switch r.URL.Path {
		case "/user":
			fmt.Fprint(w, `{"login":"reviewd-bot"}`)
		case "/repos/o/r/pulls":
			fmt.Fprint(w, `[]`)
		case "/orgs/o/repos":
			fmt.Fprint(w, `[{"full_name":"o/r"}]`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type result struct {
	code int
	out  string
	err  string
}

func runCmd(t *testing.T, e testEnv, args ...string) result {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(context.Background(), args, environment{
		stdout: &out, stderr: &errb, home: e.home, apiBase: e.api, goos: e.goos, runner: e.runner,
		getenv:   func(k string) string { return map[string]string{"GH_TOKEN": token, "REVIEWD_CONFIG": e.envConfig}[k] },
		lookPath: func(n string) (string, error) { return "/usr/bin/" + n, nil },
	})
	return result{code, out.String(), errb.String()}
}

type testEnv struct {
	home      string
	api       string
	envConfig string
	goos      string
	runner    service.Runner
}

func writeConfig(t *testing.T, home, body string) string {
	t.Helper()
	path := filepath.Join(home, ".config", "reviewd", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func goodConfig(home string) string {
	return "[defaults]\nengine = \"echo\"\ngithub_user = \"reviewd-bot\"\nstate_dir = \"" + filepath.Join(home, "state") + "\"\n[[targets]]\norg = \"o\"\n"
}

func TestUsageAndUnknownCommands(t *testing.T) {
	e := testEnv{home: t.TempDir()}
	for _, args := range [][]string{nil, {"help"}, {"--help"}} {
		r := runCmd(t, e, args...)
		if r.code != 0 && len(args) > 0 || !strings.Contains(r.out+r.err, "daemon") {
			t.Errorf("args %v: code=%d out=%q err=%q, want usage listing the commands", args, r.code, r.out, r.err)
		}
	}
	r := runCmd(t, e, "frobnicate")
	if r.code != 2 || !strings.Contains(r.err, "unknown command") || !strings.Contains(r.err, "frobnicate") {
		t.Errorf("unknown command: %+v", r)
	}
	if r := runCmd(t, e, "version"); r.code != 0 || !strings.HasPrefix(r.out, "reviewd ") {
		t.Errorf("version: %+v", r)
	}
}

func TestConfigErrorsAreUsageErrorsThatNameTheProblem(t *testing.T) {
	home := t.TempDir()
	e := testEnv{home: home}

	r := runCmd(t, e, "validate")
	if r.code != 2 || !strings.Contains(r.err, "reviewd.example.toml") || !strings.Contains(r.err, filepath.Join(home, ".config", "reviewd", "config.toml")) {
		t.Errorf("missing config: %+v, want the default path named", r)
	}

	writeConfig(t, home, "[defaults]\nengine = \"echo\"\nsurprise = 1\n[[targets]]\norg = \"o\"\n")
	r = runCmd(t, e, "validate")
	if r.code != 2 || !strings.Contains(r.err, "surprise") {
		t.Errorf("unknown key: %+v, want it named", r)
	}
}

func TestConfigPathComesFromFlagThenEnvironmentThenDefault(t *testing.T) {
	home := t.TempDir()
	srv := server(t)
	flagPath := filepath.Join(home, "flag.toml")
	envPath := filepath.Join(home, "env.toml")
	for _, p := range []string{flagPath, envPath} {
		if err := os.WriteFile(p, []byte(goodConfig(home)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e := testEnv{home: home, api: srv.URL, envConfig: envPath}

	if r := runCmd(t, e, "status", "--config", flagPath); r.code != 0 {
		t.Errorf("--config: %+v", r)
	}
	if r := runCmd(t, e, "status"); r.code != 0 {
		t.Errorf("REVIEWD_CONFIG: %+v", r)
	}
	e.envConfig = filepath.Join(home, "nope.toml")
	if r := runCmd(t, e, "status"); r.code != 2 || !strings.Contains(r.err, "nope.toml") {
		t.Errorf("bad REVIEWD_CONFIG should win over the default and be reported: %+v", r)
	}
}

func TestValidatePrintsTheReportAndSignalsFailure(t *testing.T) {
	home := t.TempDir()
	srv := server(t)
	writeConfig(t, home, goodConfig(home))
	e := testEnv{home: home, api: srv.URL}

	r := runCmd(t, e, "validate")
	if r.code != 0 || !strings.Contains(r.out, "GitHub token") || strings.Contains(r.out+r.err, token) {
		t.Errorf("validate: %+v", r)
	}

	writeConfig(t, home, strings.Replace(goodConfig(home), "reviewd-bot", "somebody-else", 1))
	r = runCmd(t, e, "validate")
	if r.code != 1 || !strings.Contains(r.out, "FAIL") {
		t.Errorf("validate with the wrong account: %+v, want exit 1 and a FAIL line", r)
	}
}

func TestOnceFlagsReplaceTheConfiguredTargets(t *testing.T) {
	home := t.TempDir()
	srv := server(t) // fails the test on any /orgs/ listing it does not expect
	writeConfig(t, home, "[defaults]\nengine = \"muse\"\ngithub_user = \"reviewd-bot\"\nstate_dir = \""+filepath.Join(home, "state")+"\"\n[[targets]]\norg = \"unreachable-org\"\n")
	e := testEnv{home: home, api: srv.URL}

	r := runCmd(t, e, "once", "--repo", "o/r", "--engine", "echo")
	if r.code != 0 || !strings.Contains(r.out, "repos 1") {
		t.Errorf("once --repo: %+v, want exactly the one repository polled", r)
	}
	if r := runCmd(t, e, "once", "--repo", "o/r", "--org", "o", "--engine", "echo"); r.code != 2 {
		t.Errorf("once with both --repo and --org: %+v, want a usage error", r)
	}
	if r := runCmd(t, e, "once", "--repo", "not-a-repo", "--engine", "echo"); r.code != 2 {
		t.Errorf("once --repo without owner/name: %+v, want a usage error", r)
	}
}

func TestOnceExitsNonZeroWhenARepositoryCannotBeListed(t *testing.T) {
	home := t.TempDir()
	srv := serverWith(t, true)
	writeConfig(t, home, goodConfig(home))
	r := runCmd(t, testEnv{home: home, api: srv.URL}, "once", "--repo", "o/r", "--engine", "echo")
	if r.code != 1 || !strings.Contains(r.out, "repo errors 1") {
		t.Errorf("once with a failing listing: %+v, want exit 1 so a scheduler notices", r)
	}
}

func TestApplyOverrides(t *testing.T) {
	base := func() *config.Config {
		return &config.Config{
			Defaults: config.Defaults{Engine: "muse"},
			Targets:  []config.Target{{Org: "a", Engine: "muse", Model: "m"}, {Repo: "b/c", Engine: "claude"}},
		}
	}
	c := base()
	applyOverrides(c, "", "", "")
	if len(c.Targets) != 2 || c.Targets[0].Engine != "muse" {
		t.Errorf("no flags changed the config: %+v", c)
	}
	c = base()
	applyOverrides(c, "x/y", "", "echo")
	if len(c.Targets) != 1 || c.Targets[0].Repo != "x/y" || c.Defaults.Engine != "echo" || c.Targets[0].Engine != "" {
		t.Errorf("--repo --engine: %+v", c)
	}
	c = base()
	applyOverrides(c, "", "z", "echo")
	if len(c.Targets) != 1 || c.Targets[0].Org != "z" {
		t.Errorf("--org: %+v", c)
	}
	c = base()
	applyOverrides(c, "", "", "echo")
	for _, tg := range c.Targets {
		if tg.Engine != "" {
			t.Errorf("--engine left a per-target engine %q that would beat it: %+v", tg.Engine, c)
		}
	}
}

func TestDaemonFailsWhenAnotherOneHoldsTheStateDirectory(t *testing.T) {
	home := t.TempDir()
	srv := server(t)
	writeConfig(t, home, goodConfig(home))
	held, err := lock.Acquire(filepath.Join(home, "state", "reviewd.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"daemon"}, environment{
		stdout: &out, stderr: &errb, home: home, apiBase: srv.URL,
		getenv:   func(k string) string { return map[string]string{"GH_TOKEN": token}[k] },
		lookPath: func(n string) (string, error) { return "/usr/bin/" + n, nil },
	})
	if code != 1 || !strings.Contains(errb.String(), "another reviewd") {
		t.Errorf("code=%d stderr=%q, want exit 1 naming the other daemon", code, errb.String())
	}
}

func TestMigrateLedgerImportsTheOldTSVOnce(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	tsv := filepath.Join(home, "reviewed.tsv")
	if err := os.WriteFile(tsv, []byte("101\taaa\t9001\t2026-09-01T00:00:00Z\n102\tbbb\tunknown\t2026-09-02T00:00:00Z\ngarbage line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := testEnv{home: home}

	r := runCmd(t, e, "migrate-ledger", "--from", tsv, "--repo", "eshu-hq/eshu")
	if r.code != 0 || !strings.Contains(r.out, "imported 2") || !strings.Contains(r.out, "skipped 1") {
		t.Errorf("first import: %+v", r)
	}
	r = runCmd(t, e, "migrate-ledger", "--from", tsv, "--repo", "eshu-hq/eshu")
	if r.code != 0 || !strings.Contains(r.out, "imported 0") || !strings.Contains(r.out, "already present 2") {
		t.Errorf("second import: %+v, want it idempotent", r)
	}
	if r := runCmd(t, e, "migrate-ledger", "--from", tsv); r.code != 2 {
		t.Errorf("missing --repo: %+v, want a usage error", r)
	}
	if r := runCmd(t, e, "migrate-ledger", "--from", filepath.Join(home, "absent.tsv"), "--repo", "a/b"); r.code != 1 {
		t.Errorf("missing file: %+v, want exit 1", r)
	}
	if r := runCmd(t, e, "migrate-ledger", "--from", tsv, "--repo", "no-slash"); r.code != 2 {
		t.Errorf("bad --repo: %+v, want a usage error", r)
	}
	if st := runCmd(t, e, "status"); !strings.Contains(st.out, "reviews recorded: 2") {
		t.Errorf("status after import: %+v", st)
	}
}

func TestDaemonStopsOnCancelAndWritesItsLog(t *testing.T) {
	home := t.TempDir()
	srv := server(t)
	writeConfig(t, home, goodConfig(home))
	ctx, cancel := context.WithCancel(context.Background())
	var out, errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"daemon"}, environment{
			stdout: &out, stderr: &errb, home: home, apiBase: srv.URL,
			getenv:   func(k string) string { return map[string]string{"GH_TOKEN": token}[k] },
			lookPath: func(n string) (string, error) { return "/usr/bin/" + n, nil },
		})
	}()
	logPath := filepath.Join(home, "state", "reviewd.log")
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(logPath); err == nil && strings.Contains(string(b), "reviewd started") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon never logged its start; stderr=%q", errb.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("daemon exit = %d, stderr=%q", code, errb.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not stop after cancel")
	}
	b, _ := os.ReadFile(logPath)
	if strings.Contains(string(b), token) {
		t.Error("the log contains the token")
	}
}

type fakeRunner struct{ calls []string }

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (string, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	return "", nil
}

func TestInstallServiceDryRunShowsTheUnitForTheConfigFile(t *testing.T) {
	home := t.TempDir()
	cfgPath := writeConfig(t, home, goodConfig(home))
	run := &fakeRunner{}
	r := runCmd(t, testEnv{home: home, goos: "linux", runner: run}, "install-service", "--dry-run")
	if r.code != 0 {
		t.Fatalf("install-service --dry-run: %+v", r)
	}
	for _, want := range []string{"ExecStart=", "daemon --config " + cfgPath, "PATH=/usr/bin:/bin", "reviewd.service"} {
		if !strings.Contains(r.out, want) {
			t.Errorf("output missing %q:\n%s", want, r.out)
		}
	}
	if len(run.calls) != 0 {
		t.Errorf("dry run executed %v", run.calls)
	}
}

func TestInstallServiceWritesTheUnitAndUninstallRemovesIt(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	run := &fakeRunner{}
	e := testEnv{home: home, goos: "darwin", runner: run}

	r := runCmd(t, e, "install-service")
	if r.code != 0 {
		t.Fatalf("install-service: %+v", r)
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", "dev.reviewd.plist")
	if _, err := os.Stat(plist); err != nil {
		t.Errorf("no plist: %v", err)
	}
	if !strings.Contains(strings.Join(run.calls, "|"), "launchctl bootstrap") {
		t.Errorf("service was not started: %v", run.calls)
	}

	r = runCmd(t, e, "uninstall-service")
	if r.code != 0 {
		t.Fatalf("uninstall-service: %+v", r)
	}
	if _, err := os.Stat(plist); !os.IsNotExist(err) {
		t.Errorf("plist still there: %v", err)
	}
}

func TestInstallServiceNeedsAValidConfigAndASupportedOS(t *testing.T) {
	home := t.TempDir()
	if r := runCmd(t, testEnv{home: home, goos: "linux"}, "install-service", "--dry-run"); r.code != 2 {
		t.Errorf("without a config: %+v, want exit 2", r)
	}
	writeConfig(t, home, goodConfig(home))
	if r := runCmd(t, testEnv{home: home, goos: "windows"}, "install-service", "--dry-run"); r.code != 1 || !strings.Contains(r.err, "windows") {
		t.Errorf("on windows: %+v, want exit 1 naming the OS", r)
	}
}

func TestOnceRejectsANegativePR(t *testing.T) {
	home := t.TempDir()
	srv := server(t)
	writeConfig(t, home, goodConfig(home))
	// The --dry-run and --pr paths that do real work are covered end to end in
	// e2e_test.go; here only the flag check, which must run before anything else.
	if r := runCmd(t, testEnv{home: home, api: srv.URL}, "once", "--repo", "o/r", "--pr", "-3"); r.code != 2 {
		t.Errorf("once --pr -3: %+v, want a usage error", r)
	}
}

func TestDryRunFlagReachesTheAppAsDryRun(t *testing.T) {
	var out, errb bytes.Buffer
	e := environment{stdout: &out, stderr: &errb, home: t.TempDir()}

	o := e.onceOptions(7, true)
	if o.DryRun == nil || o.OnlyPR != 7 {
		t.Errorf("onceOptions(7, true) = %+v, want DryRun set and OnlyPR 7", o)
	}
	o.DryRun.Write([]byte("x"))
	if out.String() != "x" {
		t.Errorf("dry-run output goes to %q, want stdout", out.String())
	}
	if o := e.onceOptions(0, false); o.DryRun != nil || o.OnlyPR != 0 {
		t.Errorf("onceOptions(0, false) = %+v, want a real run", o)
	}
}

func TestInstallSkillDefaultsToTheUsersClaudeDirectories(t *testing.T) {
	home := t.TempDir()
	r := runCmd(t, testEnv{home: home}, "install-skill")
	if r.code != 0 {
		t.Fatalf("install-skill: %+v", r)
	}
	for _, p := range []string{
		filepath.Join(home, ".claude", "skills", "hostile-review", "SKILL.md"),
		filepath.Join(home, ".claude", "skills", "hostile-review", "references", "severity.md"),
		filepath.Join(home, ".claude", "agents", "hostile-reviewer.md"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing %s: %v", p, err)
		}
	}
	if !strings.Contains(r.out, "hostile-review") {
		t.Errorf("output does not name what was installed: %q", r.out)
	}
}

func TestInstallSkillRepoWritesTheAgentsLayout(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	if r := runCmd(t, testEnv{home: home}, "install-skill", "--repo", repo); r.code != 0 {
		t.Fatalf("install-skill --repo: %+v", r)
	}
	for _, p := range []string{
		filepath.Join(repo, ".agents", "skills", "hostile-review", "SKILL.md"),
		filepath.Join(repo, ".agents", "agents", "hostile-reviewer.md"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing %s: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); err == nil {
		t.Error("--repo also wrote into the home directory")
	}
}

func TestInstallSkillFlagsAndRefusals(t *testing.T) {
	home := t.TempDir()
	e := testEnv{home: home}
	if r := runCmd(t, e, "install-skill", "--repo", "/x", "--skills-dir", "/y"); r.code != 2 {
		t.Errorf("--repo with --skills-dir: %+v, want a usage error", r)
	}
	if r := runCmd(t, e, "install-skill", "--repo", "/x", "--agents-dir", "/y"); r.code != 2 {
		t.Errorf("--repo with --agents-dir: %+v, want a usage error", r)
	}
	if r := runCmd(t, e, "install-skill", "--no-agent", "--dry-run"); r.code != 0 || !strings.Contains(r.out, "Would install") || strings.Contains(r.out, "agent to") {
		t.Errorf("--no-agent --dry-run: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); err == nil {
		t.Error("a dry run created files")
	}
	dir := filepath.Join(home, ".claude", "skills", "hostile-review")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("hand written"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := runCmd(t, e, "install-skill"); r.code != 1 || !strings.Contains(r.err, "--force") {
		t.Errorf("install over a hand-written skill: %+v, want exit 1 naming --force", r)
	}
	if r := runCmd(t, e, "install-skill", "--force"); r.code != 0 {
		t.Errorf("--force: %+v", r)
	}
}

func TestInstallSkillWithoutAHomeDirectoryIsAUsageErrorNotAWriteIntoTheCurrentDirectory(t *testing.T) {
	cwd := t.TempDir()
	old, _ := os.Getwd()
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	r := runCmd(t, testEnv{home: ""}, "install-skill")
	if r.code != 2 || !strings.Contains(r.err, "home directory") {
		t.Errorf("install-skill with no home: %+v, want exit 2 naming the home directory", r)
	}
	if _, err := os.Stat(filepath.Join(cwd, ".claude")); err == nil {
		t.Error("it wrote a .claude tree into the current directory")
	}
	// The agent directory also defaults to the home directory, so an explicit
	// skills directory alone is not enough unless the agent is skipped.
	if r := runCmd(t, testEnv{home: ""}, "install-skill", "--skills-dir", filepath.Join(t.TempDir(), "s")); r.code != 2 || !strings.Contains(r.err, "agents") {
		t.Errorf("install-skill --skills-dir only, no home: %+v, want exit 2 about the agents directory", r)
	}
	// Explicit directories need no home.
	dir := t.TempDir()
	if r := runCmd(t, testEnv{home: ""}, "install-skill", "--skills-dir", filepath.Join(dir, "s"), "--no-agent"); r.code != 0 {
		t.Errorf("explicit --skills-dir without a home: %+v", r)
	}
}

func TestInstallSkillRepoMustBeAnExistingDirectory(t *testing.T) {
	home := t.TempDir()
	missing := filepath.Join(home, "typo-repo")
	if r := runCmd(t, testEnv{home: home}, "install-skill", "--repo", missing); r.code != 2 || !strings.Contains(r.err, "--repo") {
		t.Errorf("--repo of a missing directory: %+v, want exit 2", r)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("a typo in --repo created a directory tree")
	}
	file := filepath.Join(home, "afile")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if r := runCmd(t, testEnv{home: home}, "install-skill", "--repo", file); r.code != 2 {
		t.Errorf("--repo of a file: %+v, want exit 2", r)
	}
}

func TestInstallSkillExpandsTildeInDirectoryFlags(t *testing.T) {
	home := t.TempDir()
	if r := runCmd(t, testEnv{home: home}, "install-skill", "--skills-dir", "~/my-skills", "--no-agent"); r.code != 0 {
		t.Fatalf("install-skill --skills-dir ~/my-skills: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(home, "my-skills", "hostile-review", "SKILL.md")); err != nil {
		t.Errorf("~ was not expanded to the home directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join("~")); err == nil {
		os.RemoveAll("~")
		t.Error("a literal directory named ~ was created in the current directory")
	}
}
