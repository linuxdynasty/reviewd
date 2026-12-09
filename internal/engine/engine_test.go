package engine

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

const canned = `{"verdict":"ok","proof_tier":"unit","summary":[],"not_checked":[],"findings":[]}`

// fakeMuse writes an executable that records how it was called and prints out.
// body runs after the recording and decides the exit status.
func fakeMuse(t *testing.T, body string) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "call.log")
	bin = filepath.Join(dir, "muse")
	script := `#!/bin/sh
{
  echo "ARGS: $*"
  prev=""
  for a in "$@"; do
    case "$prev" in
      --prompt-file) echo "PROMPT: $(cat "$a")";;
      --output-schema) echo "SCHEMA: $(cat "$a")";;
    esac
    prev="$a"
  done
  env | sort | sed 's/^/ENV: /'
} > "` + log + `"
` + body + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func readLog(t *testing.T, log string) string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMuseRunsReadOnlyInTheWorkspaceWithTheSchema(t *testing.T) {
	bin, log := fakeMuse(t, "echo '"+canned+"'")
	ws := t.TempDir()
	out, err := Muse{Bin: bin}.Review(context.Background(), Request{Workspace: ws, Prompt: "review this <carefully>", Model: "muse-test-1"})
	if err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	if strings.TrimSpace(string(out)) != canned {
		t.Errorf("output = %q, want the engine's stdout", out)
	}
	got := readLog(t, log)
	for _, want := range []string{
		"exec", "--provider meta", "--model muse-test-1", "--workspace " + ws,
		"--disable-write", "--disable-approval", "--user-input-auto-resolve", "--no-session-log",
		// The default network mode is an open proxy: code the model runs could send
		// out anything it can read. Restricted closes it.
		"--sandbox-network restricted",
		"PROMPT: review this <carefully>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("muse was not called with %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "--trust-workspace") || strings.Contains(got, "--yolo") || strings.Contains(got, "--disable-sandbox") {
		t.Errorf("muse was given a trust or sandbox override that the PR's own files could abuse:\n%s", got)
	}
	// The prompt travels by file, not argv, so it is not limited by argument size
	// or visible in the process list.
	if strings.Contains(strings.SplitN(got, "\n", 2)[0], "review this") {
		t.Error("prompt text appears in argv")
	}
	var schema map[string]any
	raw := got[strings.Index(got, "SCHEMA: ")+len("SCHEMA: "):]
	if err := json.Unmarshal([]byte(strings.SplitN(raw, "\nPROMPT: ", 2)[0]), &schema); err != nil {
		t.Errorf("the schema file muse was handed is not valid JSON: %v", err)
	}
}

func TestMusePassesReasoningEffortFromRequest(t *testing.T) {
	for _, tc := range []struct {
		name       string
		effort     string
		wantEffort string
	}{
		{"empty defaults to high", "", "high"},
		{"explicit xhigh", "xhigh", "xhigh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, log := fakeMuse(t, "echo '"+canned+"'")
			if _, err := (Muse{Bin: bin}).Review(context.Background(), Request{
				Workspace: t.TempDir(),
				Prompt:    "p",
				Effort:    tc.effort,
			}); err != nil {
				t.Fatalf("Review() error = %v", err)
			}
			got := readLog(t, log)
			wantFlag := "--reasoning-effort " + tc.wantEffort
			if !strings.Contains(got, wantFlag) {
				t.Errorf("muse was not called with %q:\n%s", wantFlag, got)
			}
		})
	}
}

func TestMuseNeverSeesTheGitHubTokenOrOtherSecrets(t *testing.T) {
	t.Setenv("GH_TOKEN", "ghp_must_not_reach_the_engine")
	t.Setenv("GITHUB_TOKEN", "ghp_must_not_reach_the_engine_either")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws_must_not_reach_the_engine")
	t.Setenv("META_API_KEY", "meta_key_the_engine_may_have")
	bin, log := fakeMuse(t, "echo '"+canned+"'")
	if _, err := (Muse{Bin: bin}).Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	for _, secret := range []string{"ghp_must_not", "aws_must_not"} {
		if strings.Contains(got, secret) {
			t.Errorf("engine environment contains %q:\n%s", secret, got)
		}
	}
	if !strings.Contains(got, "ENV: META_API_KEY=meta_key_the_engine_may_have") {
		t.Error("the engine's own API key was dropped, so headless auth would break")
	}
	if !strings.Contains(got, "ENV: PATH=") || !strings.Contains(got, "ENV: HOME=") {
		t.Error("PATH or HOME missing: the engine could not find rg or its login")
	}
}

func TestMuseFailureIsAnErrorWithTheTailOfStderr(t *testing.T) {
	bin, _ := fakeMuse(t, "echo 'login required: run muse login' >&2; echo '"+canned+"'; exit 3")
	out, err := Muse{Bin: bin}.Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"})
	if err == nil {
		t.Fatalf("Review() = %q, nil; want an error for exit 3 even though stdout looks valid", out)
	}
	if !strings.Contains(err.Error(), "login required") || !strings.Contains(err.Error(), "3") {
		t.Errorf("error = %v, want the exit status and stderr", err)
	}
}

func TestMuseOutputBeyondTheLimitIsAnError(t *testing.T) {
	bin, _ := fakeMuse(t, "head -c 3000000 /dev/zero | tr '\\0' 'x'")
	if _, err := (Muse{Bin: bin}).Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"}); err == nil {
		t.Fatal("Review() succeeded with 3 MB of output, want the limit enforced")
	}
}

func TestCancellingTheContextKillsMuseAndItsChildren(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "child-survived")
	bin, _ := fakeMuse(t, "(sleep 2; touch "+marker+") &\nsleep 30")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := Muse{Bin: bin}.Review(ctx, Request{Workspace: t.TempDir(), Prompt: "p"})
	if err == nil {
		t.Fatal("Review() succeeded, want a cancellation error")
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("Review() took %v after cancel, want the process killed promptly", time.Since(start))
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Error("a child process outlived the cancelled review")
	}
}

func TestEchoReturnsItsReportWithoutRunningAnything(t *testing.T) {
	out, err := Echo{Report: []byte(canned)}.Review(context.Background(), Request{})
	if err != nil || string(out) != canned {
		t.Errorf("Echo = %q, %v", out, err)
	}
}

func TestEchoAccountsForEveryCatalogProofRequirementAsMissing(t *testing.T) {
	eng, err := New("echo", "")
	if err != nil {
		t.Fatalf("New(echo) error = %v", err)
	}
	out, err := eng.Review(context.Background(), Request{})
	if err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	var got struct {
		Proof []struct {
			Requirement string `json:"requirement"`
			Status      string `json:"status"`
			Evidence    string `json:"evidence"`
		} `json:"proof"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal echo report: %v", err)
	}
	byReq := make(map[string]string, len(got.Proof))
	for _, row := range got.Proof {
		byReq[row.Requirement] = row.Status
		if strings.TrimSpace(row.Evidence) == "" {
			t.Errorf("echo proof row %q has blank evidence", row.Requirement)
		}
	}
	for _, id := range proofreq.AllIDs() {
		if byReq[id] != "missing" {
			t.Errorf("echo proof status for %q = %q, want %q", id, byReq[id], "missing")
		}
	}
}

func TestEchoReportsOneMissingRowPerRequestedAndCatalogID(t *testing.T) {
	eng, err := New("echo", "")
	if err != nil {
		t.Fatalf("New(echo) error = %v", err)
	}
	out, err := eng.Review(context.Background(), Request{ProofIDs: []string{"focused-tests", "repo-formal-model", "operator-soak"}})
	if err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	var got struct {
		Proof []struct {
			Requirement string `json:"requirement"`
			Status      string `json:"status"`
			Evidence    string `json:"evidence"`
		} `json:"proof"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal echo report: %v", err)
	}
	rows := map[string]int{}
	for _, row := range got.Proof {
		rows[row.Requirement]++
		if row.Status != "missing" || row.Evidence != "echo engine: no review was performed" {
			t.Errorf("echo row %+v, want the missing placeholder", row)
		}
	}
	want := append(proofreq.AllIDs(), "repo-formal-model", "operator-soak")
	for _, id := range want {
		if rows[id] != 1 {
			t.Errorf("echo has %d rows for %q, want 1", rows[id], id)
		}
	}
	if len(got.Proof) != len(want) {
		t.Errorf("echo has %d rows, want %d", len(got.Proof), len(want))
	}
}

func TestNewKnowsOnlyRealEngines(t *testing.T) {
	if e, err := New("muse", "/bin/muse"); err != nil || e == nil {
		t.Errorf("New(muse) = %v, %v", e, err)
	}
	if e, err := New("echo", ""); err != nil || e == nil {
		t.Errorf("New(echo) = %v, %v", e, err)
	}
	if _, err := New("not-a-real-engine", ""); err == nil || !strings.Contains(err.Error(), "not-a-real-engine") {
		t.Errorf("New(not-a-real-engine) error = %v, want it to name the unsupported engine", err)
	}
}

func TestTailBufferKeepsOnlyTheEnd(t *testing.T) {
	var b tailBuffer
	b.keep = 10
	// io.Copy is how exec fills it, so test through that path.
	if _, err := io.Copy(&b, strings.NewReader(strings.Repeat("a", 5000)+"0123456789")); err != nil {
		t.Fatal(err)
	}
	if b.String() != "0123456789" {
		t.Errorf("tail = %q, want the last 10 bytes", b.String())
	}
}

func TestMuseTrustsTheWorkspaceOnlyWhenAsked(t *testing.T) {
	bin, log := fakeMuse(t, "echo '"+canned+"'")
	if _, err := (Muse{Bin: bin}).Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p", TrustWorkspace: true}); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); !strings.Contains(got, "--trust-workspace") {
		t.Errorf("trusted request did not pass --trust-workspace:\n%s", got)
	}
}

func TestMuseDoesNotOpenTheNetworkOrLoadThePersonalContextOfTheMachine(t *testing.T) {
	bin, log := fakeMuse(t, "echo '"+canned+"'")
	if _, err := (Muse{Bin: bin}).Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	// Muse's default mode is an open proxy (a probe reached the internet and a
	// loopback listener through it), so leaving the flag out is not "no network".
	if !strings.Contains(got, "--sandbox-network restricted") {
		t.Errorf("the model's shell was not given the restricted network, which is the only way to stop it sending out anything it can read:\n%s", got)
	}
	if !strings.Contains(got, "--no-foreign-personal-context") {
		t.Errorf("the owner's personal rules and skills would load into a session whose output is posted:\n%s", got)
	}
}

func TestChildrenAreKilledEvenWhenMuseExitsNormally(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	bin, _ := fakeMuse(t, "sleep 300 >/dev/null 2>&1 &\necho $! > "+pidFile+"\necho '"+canned+"'")
	if _, err := (Muse{Bin: bin}).Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Errorf("a process started by the engine (pid %d) outlived the review", pid)
}
