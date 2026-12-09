package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
echo '{"verdict":"fake muse","proof_tier":"unit","summary":[],"proof":[{"requirement":"focused-tests","status":"satisfied","evidence":"go test ./... passed"}],"not_checked":[],"findings":[]}'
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
				t.Errorf("muse was run with its write tool enabled:\n%s", got)
			}
		})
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

func TestReasoningEffortReachesMuseFromConfig(t *testing.T) {
	for _, tc := range []struct {
		name           string
		extra          string
		targetOverride string
		wantEffort     string
	}{
		{"default omits config and uses engine high", "", "", "high"},
		{"defaults xhigh reaches muse", `reasoning_effort = "xhigh"`, "", "xhigh"},
		{"target override wins over defaults", `reasoning_effort = "xhigh"`, "max", "max"},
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
			cfg.Targets[0].ReasoningEffort = tc.targetOverride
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
			wantFlag := "--reasoning-effort " + tc.wantEffort
			if !strings.Contains(got, wantFlag) {
				t.Errorf("muse args missing %q:\n%s", wantFlag, got)
			}
		})
	}
}
