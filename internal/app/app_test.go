package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/lock"
)

func testConfig(t *testing.T, state string, extra string) *config.Config {
	t.Helper()
	return testConfigWithTargets(t, state, extra, "[[targets]]\norg = \"o\"\n")
}

func testConfigWithTargets(t *testing.T, state, extra, targets string) *config.Config {
	t.Helper()
	src := "[defaults]\nengine = \"echo\"\ngithub_user = \"reviewd-bot\"\nstate_dir = \"" + state + "\"\n" + extra + "\n" + targets
	cfg, err := config.Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

type env struct {
	gh    *fakeGitHub
	state string
	opts  Options
}

func newEnv(t *testing.T) *env {
	t.Helper()
	remote, base, head := gitRemote(t)
	gh := newFakeGitHub(t, base, head)
	state := t.TempDir()
	return &env{gh: gh, state: state, opts: Options{
		Home:      t.TempDir(),
		Getenv:    func(k string) string { return map[string]string{"GH_TOKEN": testToken}[k] },
		APIBase:   gh.srv.URL,
		RemoteURL: func(string) string { return "file://" + remote },
		LookPath:  func(n string) (string, error) { return "/usr/bin/" + n, nil },
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	}}
}

func TestOnceReviewsTheOpenPullRequestAndRecordsIt(t *testing.T) {
	e := newEnv(t)
	cfg := testConfig(t, e.state, "")
	a, err := New(context.Background(), cfg, e.opts)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer a.Close()

	st, err := a.Once(context.Background())
	if err != nil {
		t.Fatalf("Once() error = %v", err)
	}
	if st.Repos != 1 || st.Reviewed != 1 || st.Failed != 0 {
		t.Fatalf("stats = %+v, want o/r reviewed (o/old is archived and skipped)", st)
	}
	reviews, reactions := e.gh.snapshot()
	if len(reviews) != 1 {
		t.Fatalf("posted %d reviews, want 1", len(reviews))
	}
	if reviews[0]["event"] != "COMMENT" || reviews[0]["commit_id"] != e.gh.headSHA {
		t.Errorf("review = %v, want a COMMENT review pinned to the reviewed head", reviews[0])
	}
	if reactions != 1 {
		t.Errorf("reactions = %d, want the thumbs-up for a clean echo review", reactions)
	}

	st, err = a.Once(context.Background())
	if err != nil || st.Reviewed != 0 || st.AlreadyReviewed != 1 {
		t.Errorf("second Once = %+v, %v, want the head skipped", st, err)
	}
	if reviews, _ := e.gh.snapshot(); len(reviews) != 1 {
		t.Errorf("posted %d reviews after the second run, want still 1", len(reviews))
	}
}

func TestEveryRequestCarriesTheTokenAndNothingElseDoes(t *testing.T) {
	e := newEnv(t)
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, h := range e.gh.authSeen {
		if h != "Bearer "+testToken {
			t.Errorf("Authorization = %q", h)
		}
	}
	entries, _ := os.ReadDir(e.state)
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(e.state, ent.Name()))
		if strings.Contains(string(b), testToken) {
			t.Errorf("state file %s contains the token", ent.Name())
		}
	}
}

func TestNewRefusesToStartWithoutATokenOrWithTheWrongAccount(t *testing.T) {
	e := newEnv(t)
	e.opts.Getenv = func(string) string { return "" }
	if _, err := New(context.Background(), testConfig(t, e.state, ""), e.opts); err == nil || !strings.Contains(err.Error(), "GH_TOKEN") {
		t.Errorf("New() without a token: error = %v, want it to name GH_TOKEN", err)
	}

	e = newEnv(t)
	e.gh.login = "someone-else"
	_, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err == nil || !strings.Contains(err.Error(), "someone-else") || strings.Contains(err.Error(), testToken) {
		t.Errorf("New() as the wrong account: error = %v, want the mismatch named and no token", err)
	}
}

func TestValidateReportsEachProblemWithoutLeakingTheToken(t *testing.T) {
	e := newEnv(t)
	cfg := testConfig(t, e.state, "")
	rep := Validate(context.Background(), cfg, e.opts)
	if !rep.OK() {
		t.Fatalf("Validate() failed on a good setup:\n%s", rep)
	}

	e.opts.LookPath = func(n string) (string, error) {
		if n == "rg" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + n, nil
	}
	rep = Validate(context.Background(), cfg, e.opts)
	if rep.OK() || !strings.Contains(rep.String(), "rg") {
		t.Errorf("Validate() without rg:\n%s", rep)
	}

	e = newEnv(t)
	e.gh.login = "someone-else"
	rep = Validate(context.Background(), cfg, e.opts)
	if rep.OK() || !strings.Contains(rep.String(), "someone-else") {
		t.Errorf("Validate() as the wrong account:\n%s", rep)
	}
	if strings.Contains(rep.String(), testToken) {
		t.Error("the validate report leaks the token")
	}

	e = newEnv(t)
	e.opts.Getenv = func(string) string { return "" }
	rep = Validate(context.Background(), cfg, e.opts)
	if rep.OK() || !strings.Contains(rep.String(), "GH_TOKEN") {
		t.Errorf("Validate() without a token:\n%s", rep)
	}

	e = newEnv(t)
	museCfg := testConfig(t, e.state, "")
	museCfg.Defaults.Engine = "muse"
	e.opts.LookPath = func(n string) (string, error) {
		if n == "muse" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + n, nil
	}
	rep = Validate(context.Background(), museCfg, e.opts)
	if rep.OK() || !strings.Contains(rep.String(), "muse") {
		t.Errorf("Validate() without the muse binary:\n%s", rep)
	}
}

func TestOnlyOneDaemonRunsPerStateDirectory(t *testing.T) {
	e := newEnv(t)
	e.opts.Interval = 20 * time.Millisecond
	cfg := testConfig(t, e.state, "")

	first, err := New(context.Background(), cfg, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- first.Daemon(ctx) }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, held := lock.Holder(filepath.Join(e.state, "reviewd.lock")); held {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon never took the lock")
		}
		time.Sleep(5 * time.Millisecond)
	}

	second, err := New(context.Background(), cfg, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := second.Daemon(context.Background()); !errors.Is(err, lock.ErrLocked) {
		t.Errorf("second Daemon() error = %v, want ErrLocked", err)
	}

	waitFor(t, "a heartbeat after the first review", func() bool {
		s, err := Status(cfg, e.opts)
		return err == nil && !strings.Contains(s, "no cycle yet") && strings.Contains(s, "reviews recorded: 1")
	})
	status, _ := Status(cfg, e.opts)
	if !strings.Contains(status, "running") || !strings.Contains(status, "reviews recorded: 1") {
		t.Errorf("status = %q, want it to say running and count the review", status)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Daemon() error on shutdown = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not stop after cancel")
	}
	if status, _ := Status(cfg, e.opts); !strings.Contains(status, "not running") {
		t.Errorf("status after shutdown = %q, want not running", status)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStatusBeforeAnyRunExplainsItself(t *testing.T) {
	e := newEnv(t)
	status, err := Status(testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatalf("Status() error = %v", err)
	}
	if !strings.Contains(status, "not running") || !strings.Contains(status, "no cycle yet") {
		t.Errorf("status = %q", status)
	}
}

func TestDraftsAreSkippedUnlessConfiguredOtherwise(t *testing.T) {
	e := newEnv(t)
	e.gh.draft = true
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Once(context.Background())
	a.Close()
	if st.Drafts != 1 || st.Reviewed != 0 {
		t.Errorf("stats = %+v, want the draft skipped by default", st)
	}

	e = newEnv(t)
	e.gh.draft = true
	a, err = New(context.Background(), testConfig(t, e.state, "skip_drafts = false"), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if st, _ := a.Once(context.Background()); st.Reviewed != 1 {
		t.Errorf("stats = %+v, want the draft reviewed with skip_drafts = false", st)
	}
}

func TestOneUnlistableOrgDoesNotStopTheOthers(t *testing.T) {
	e := newEnv(t)
	cfg := testConfigWithTargets(t, e.state, "", "[[targets]]\norg = \"broken\"\n[[targets]]\norg = \"o\"\n")
	a, err := New(context.Background(), cfg, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	st, err := a.Once(context.Background())
	if err != nil || st.Reviewed != 1 {
		t.Errorf("Once() = %+v, %v, want o/r reviewed although org broken failed", st, err)
	}

	allBad := testConfigWithTargets(t, e.state, "", "[[targets]]\norg = \"broken\"\n")
	b, err := New(context.Background(), allBad, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := b.Once(context.Background()); err == nil {
		t.Error("Once() succeeded with no resolvable target, want an error")
	}
}

func TestValidateFailsWhenTargetsMatchNothing(t *testing.T) {
	e := newEnv(t)
	cfg := testConfigWithTargets(t, e.state, "", "[[targets]]\norg = \"ghost\"\n")
	rep := Validate(context.Background(), cfg, e.opts)
	if rep.OK() || !strings.Contains(rep.String(), "no repositories") {
		t.Errorf("Validate() with only archived repos:\n%s", rep)
	}
}

func readBeat(t *testing.T, state string) beat {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(state, "status.json"))
	if err != nil {
		return beat{}
	}
	var hb beat
	_ = json.Unmarshal(b, &hb)
	return hb
}

func TestDaemonPollsRepeatedlyAtTheConfiguredIntervalAndSweepsOldWorkspaces(t *testing.T) {
	e := newEnv(t)
	e.opts.Interval = 20 * time.Millisecond
	stale := filepath.Join(e.state, "work", "review-crashed")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Daemon(ctx) }()

	waitFor(t, "three cycles", func() bool { return readBeat(t, e.state).Cycles >= 3 })
	if _, err := os.Stat(stale); err == nil {
		t.Error("a workspace left by a crash survived startup")
	}
	cancel()
	<-done
}

// fakeMuse is a muse executable that records how it ran and returns a clean report.
func fakeMuseBin(t *testing.T) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "muse.log")
	bin = filepath.Join(dir, "muse")
	script := `#!/bin/sh
ws=""; pf=""; prev=""
for a in "$@"; do
  [ "$prev" = "--workspace" ] && ws="$a"
  [ "$prev" = "--prompt-file" ] && pf="$a"
  prev="$a"
done
{ echo "ARGS: $*"; echo "ROOT_RULES: $(cat "$ws/AGENTS.md" 2>/dev/null)"; echo "PRIOR: $(cat "$ws/packet/prior-reviews.md" 2>/dev/null)"; echo "PROMPT: $(cat "$pf" 2>/dev/null)"; } >> ` + log + `
echo '{"verdict":"fake muse","proof_tier":"unit","summary":[],"not_checked":[],"findings":[]}'
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func TestMuseEngineGetsBaseBranchRulesAndTrustOnlyWhenEnabled(t *testing.T) {
	for _, tc := range []struct {
		name      string
		extra     string
		wantTrust bool
	}{
		{"default loads repo skills", "", true},
		{"load_repo_skills off", "load_repo_skills = false", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			bin, log := fakeMuseBin(t)
			lp := e.opts.LookPath
			e.opts.LookPath = func(n string) (string, error) {
				if n == "muse" {
					return bin, nil
				}
				return lp(n)
			}
			cfg := testConfig(t, e.state, tc.extra)
			cfg.Defaults.Engine = "muse"
			cfg.Targets[0].Engine = ""
			a, err := New(context.Background(), cfg, e.opts)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			st, err := a.Once(context.Background())
			if err != nil || st.Reviewed != 1 {
				t.Fatalf("Once() = %+v, %v", st, err)
			}
			b, _ := os.ReadFile(log)
			got := string(b)
			if trusted := strings.Contains(got, "--trust-workspace"); trusted != tc.wantTrust {
				t.Errorf("--trust-workspace = %v, want %v:\n%s", trusted, tc.wantTrust, got)
			}
			hasRules := strings.Contains(got, "ROOT_RULES: Maintainer rule.")
			if hasRules != tc.wantTrust {
				t.Errorf("base AGENTS.md at the workspace root = %v, want %v:\n%s", hasRules, tc.wantTrust, got)
			}
			if !strings.Contains(got, "P1: earlier finding") || !strings.Contains(got, "(reviewd)") {
				t.Errorf("the packet did not mark reviewd's own earlier comment, so a re-push could not tell which findings are its own:\n%s", got)
			}
			if !strings.Contains(got, "--disable-write") {
				t.Errorf("muse was not run read-only:\n%s", got)
			}
		})
	}
}

func TestNewRefusesAStateDirectoryThatIsTheHomeDirectoryOrContainsIt(t *testing.T) {
	e := newEnv(t)
	for name, dir := range map[string]string{
		"the home directory": e.opts.Home,
		"its parent":         filepath.Dir(e.opts.Home),
	} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig(t, dir, "")
			if _, err := New(context.Background(), cfg, e.opts); err == nil || !strings.Contains(err.Error(), "state_dir") {
				t.Errorf("New() with state_dir = %s: error = %v, want a refusal naming state_dir", dir, err)
			}
		})
	}
}

func TestAHeadReviewdAlreadyReviewedIsNotReviewedAgainButIsRecorded(t *testing.T) {
	e := newEnv(t)
	e.gh.reviewsJSON = `[{"id":31,"state":"COMMENTED","body":"earlier\n\n<!-- reviewd:head=` + e.gh.headSHA + ` -->","commit_id":"` + e.gh.headSHA + `","user":{"login":"reviewd-bot"}}]`
	a, err := New(context.Background(), testConfig(t, e.state, ""), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	st, err := a.Once(context.Background())
	if err != nil || st.Reviewed != 1 {
		t.Fatalf("Once() = %+v, %v", st, err)
	}
	if reviews, reactions := e.gh.snapshot(); len(reviews) != 0 || reactions != 0 {
		t.Errorf("posted %d reviews and %d reactions for a head that already had one", len(reviews), reactions)
	}
	if got := ledgerTotal(t, e.state); got != 1 {
		t.Errorf("ledger rows = %d, want the existing review recorded so the next cycle skips the head cheaply", got)
	}
}

func TestAReviewThatWouldPublishTheTokenIsNeverPosted(t *testing.T) {
	e := newEnv(t)
	bin := filepath.Join(t.TempDir(), "muse")
	script := "#!/bin/sh\necho '{\"verdict\":\"the token is " + testToken + "\",\"proof_tier\":\"unit\",\"summary\":[],\"not_checked\":[],\"findings\":[]}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	lp := e.opts.LookPath
	e.opts.LookPath = func(n string) (string, error) {
		if n == "muse" {
			return bin, nil
		}
		return lp(n)
	}
	cfg := testConfig(t, e.state, "")
	cfg.Defaults.Engine = "muse"
	a, err := New(context.Background(), cfg, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	st, _ := a.Once(context.Background())
	if st.Failed != 1 || st.Reviewed != 0 {
		t.Errorf("stats = %+v, want the review failed, not posted", st)
	}
	if reviews, reactions := e.gh.snapshot(); len(reviews) != 0 || reactions != 0 {
		t.Errorf("posted %d reviews / %d reactions although the engine output held the token", len(reviews), reactions)
	}
	if got := ledgerTotal(t, e.state); got != 0 {
		t.Errorf("ledger rows = %d, want 0", got)
	}
}

func TestRunChecksReachesTheEngineFromTheConfigAndTheNetworkIsAlwaysClosed(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		wantRun     bool
	}{
		{"default does not run the change's code", "", false},
		{"run_checks on", "run_checks = true", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			bin, log := fakeMuseBin(t)
			lp := e.opts.LookPath
			e.opts.LookPath = func(n string) (string, error) {
				if n == "muse" {
					return bin, nil
				}
				return lp(n)
			}
			cfg := testConfig(t, e.state, tc.extra)
			cfg.Defaults.Engine = "muse"
			cfg.Targets[0].Engine = ""
			a, err := New(context.Background(), cfg, e.opts)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			if st, err := a.Once(context.Background()); err != nil || st.Reviewed != 1 {
				t.Fatalf("Once() = %+v, %v", st, err)
			}
			b, _ := os.ReadFile(log)
			got := string(b)
			if !strings.Contains(got, "--sandbox-network restricted") {
				t.Errorf("the engine was started without the restricted sandbox network:\n%s", got)
			}
			if ran := strings.Contains(got, "GOCACHE=$D"); ran != tc.wantRun {
				t.Errorf("prompt invites running the change's code = %v, want %v", ran, tc.wantRun)
			}
			if blocked := strings.Contains(got, "does not execute code from the change"); blocked == tc.wantRun {
				t.Errorf("prompt says code is not executed = %v, want %v", blocked, !tc.wantRun)
			}
		})
	}
}
