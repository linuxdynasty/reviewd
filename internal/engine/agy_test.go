package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func fakeAgy(t *testing.T, body string) (bin, logFile string) {
	t.Helper()
	dir := t.TempDir()
	logFile = filepath.Join(dir, "agy.log")
	bin = filepath.Join(dir, "agy")
	script := `#!/bin/sh
{
  printf 'ARGS: %s\n' "$*"
  prev=""
  for a in "$@"; do
    case "$prev" in
      --settings) printf 'SETTINGS: %s\n' "$(cat "$a")" ;;
      --json-schema) printf 'SCHEMA: %s\n' "$(cat "$a")" ;;
    esac
    prev="$a"
  done
  printf 'STDIN: %s\n' "$(cat)"
  env | sort | sed 's/^/ENV: /'
} > "` + logFile + `"
` + body + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, logFile
}

func TestAgyAdapterRunsSandboxedWithSettingsSchemaAndStreamJSON(t *testing.T) {
	t.Setenv("GH_TOKEN", "ghp_must_not_reach_agy")
	t.Setenv("GITHUB_TOKEN", "ghp_must_not_reach_agy_either")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws_must_not_reach_agy")
	t.Setenv("OPENAI_API_KEY", "sk-openai-other")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-other")
	t.Setenv("DEEPSEEK_API_KEY", "sk-ds-other")
	t.Setenv("AGY_ADC_AUTH", "true")
	t.Setenv("GEMINI_API_KEY", "gem-test-key")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/bus")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	t.Setenv("SSH_TTY", "/dev/pts/1")

	const report = `{"verdict":"clean","proof_tier":"unit","summary":[],"not_checked":[],"findings":[],"proof":[]}`
	stream := strings.Join([]string{
		`{"event":"init","conversation_id":"c1","init":{"model":"gemini-helium"}}`,
		`{"event":"step_update","step_update":{"step_type":"tool","tool_name":"view_file"}}`,
		`{"event":"result","result":{"status":"SUCCESS","response":"prose","structured_output":` + report + `}}`,
	}, "\n")

	ws := t.TempDir()
	bin, logFile := fakeAgy(t, "printf '%s\\n' '"+stream+"'")

	eng, err := New("agy", bin)
	if err != nil {
		t.Fatalf("New(agy) error = %v", err)
	}
	if !slices.Equal(Binaries("agy"), []string{"agy"}) {
		t.Fatalf("Binaries(agy) = %v, want [agy]", Binaries("agy"))
	}

	// RunChecks=false, TrustWorkspace=false: command(*) denied, workspace not trusted.
	out, err := eng.Review(context.Background(), Request{
		Workspace: ws,
		Prompt:    "review diff <carefully>",
		Model:     "gemini-helium",
		Effort:    "xhigh",
		ProofIDs:  []string{"focused-tests", "race-tests"},
	})
	if err != nil {
		t.Fatalf("Agy.Review() error = %v", err)
	}
	if string(out) != report {
		t.Fatalf("output = %s, want %s", out, report)
	}

	got := readLog(t, logFile)
	argsLine := strings.SplitN(got, "\n", 2)[0]
	if strings.Contains(argsLine, "review diff") {
		t.Errorf("prompt text must travel on stdin, not argv:\n%s", argsLine)
	}
	for _, want := range []string{
		"--no-server",
		"--sandbox",
		"--disable-slash-commands",
		"--input-format stream-json",
		"--output-format stream-json",
		"--model gemini-helium",
		"--effort xhigh",
		"ENV: AGY_ADC_AUTH=true\n",
		"ENV: GEMINI_API_KEY=gem-test-key\n",
		"ENV: DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus\n",
		"ENV: XDG_RUNTIME_DIR=/run/user/1000\n",
		"ENV: SSH_TTY=/dev/pts/1\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("agy log missing %q:\n%s", want, got)
		}
	}
	for _, forbidden := range []string{
		"ghp_must_not_reach_agy",
		"aws_must_not_reach_agy",
		"sk-openai-other",
		"sk-ant-other",
		"sk-ds-other",
		"--dangerously-skip-permissions",
	} {
		if strings.Contains(got, forbidden) {
			t.Errorf("agy log must not contain %q:\n%s", forbidden, got)
		}
	}

	// Verify stdin is a valid stream-json user message containing the prompt.
	stdinLine := extractLogLine(t, got, "STDIN: ")
	var msg struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(stdinLine), &msg); err != nil {
		t.Fatalf("stdin is not valid JSON: %v\n%s", err, stdinLine)
	}
	if msg.Event != "user" || msg.Message.Content != "review diff <carefully>" {
		t.Errorf("stdin message = %+v, want event=user content=prompt", msg)
	}

	// Verify schema file contains proof requirement enum.
	schemaLine := extractLogLine(t, got, "SCHEMA: ")
	if !strings.Contains(schemaLine, `"focused-tests"`) || !strings.Contains(schemaLine, `"race-tests"`) {
		t.Errorf("schema missing proof ids:\n%s", schemaLine)
	}

	// Verify read-only settings file.
	settingsLine := extractLogLine(t, got, "SETTINGS: ")
	var cfg agySettings
	if err := json.Unmarshal([]byte(settingsLine), &cfg); err != nil {
		t.Fatalf("settings is not valid JSON: %v\n%s", err, settingsLine)
	}
	if cfg.ToolPermission != "proceed-in-sandbox" || !cfg.EnableTerminalSandbox || cfg.AllowNonWorkspaceAccess {
		t.Errorf("settings safety fields = %+v, want proceed-in-sandbox + sandbox + no non-workspace access", cfg)
	}
	if len(cfg.TrustedWorkspaces) != 0 {
		t.Errorf("TrustedWorkspaces = %v, want empty when TrustWorkspace=false", cfg.TrustedWorkspaces)
	}
	for _, wantDeny := range []string{"write_file(*)", "read_url(*)", "execute_url(*)", "download_url(*)", "mcp(*)", "command(*)"} {
		if !slices.Contains(cfg.Permissions.Deny, wantDeny) {
			t.Errorf("permissions.deny = %v, missing %q", cfg.Permissions.Deny, wantDeny)
		}
	}

	// RunChecks=true, TrustWorkspace=true, GoModCache set: command(*) removed,
	// writes/URLs/MCP still denied, GoModCache mounted read-only, workspace trusted.
	modCache := "/var/cache/reviewd/gomod-abc"
	if _, err := eng.Review(context.Background(), Request{
		Workspace:      ws,
		Prompt:         "check PR",
		RunChecks:      true,
		TrustWorkspace: true,
		GoModCache:     modCache,
	}); err != nil {
		t.Fatalf("Agy.Review(RunChecks=true) error = %v", err)
	}
	got2 := readLog(t, logFile)
	var cfg2 agySettings
	if err := json.Unmarshal([]byte(extractLogLine(t, got2, "SETTINGS: ")), &cfg2); err != nil {
		t.Fatalf("settings2 JSON: %v", err)
	}
	if slices.Contains(cfg2.Permissions.Deny, "command(*)") {
		t.Errorf("RunChecks=true must allow sandboxed commands, got deny=%v", cfg2.Permissions.Deny)
	}
	for _, wantDeny := range []string{"write_file(*)", "read_url(*)", "execute_url(*)", "download_url(*)", "mcp(*)"} {
		if !slices.Contains(cfg2.Permissions.Deny, wantDeny) {
			t.Errorf("RunChecks=true must still deny %q, got deny=%v", wantDeny, cfg2.Permissions.Deny)
		}
	}
	if !slices.Contains(cfg2.Permissions.Allow, "read_file("+modCache+")") {
		t.Errorf("RunChecks=true with GoModCache must allow read_file(%s), got allow=%v", modCache, cfg2.Permissions.Allow)
	}
	if !slices.Equal(cfg2.TrustedWorkspaces, []string{ws}) {
		t.Errorf("TrustWorkspace=true TrustedWorkspaces = %v, want [%s]", cfg2.TrustedWorkspaces, ws)
	}
}

func TestAgyAdapterOmitsEffortWhenEmpty(t *testing.T) {
	bin, logFile := fakeAgy(t, `printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","structured_output":{"verdict":"ok"}}}'`)
	if _, err := (Agy{Bin: bin}).Review(context.Background(), Request{
		Workspace: t.TempDir(),
		Prompt:    "p",
		Model:     "gemini-helium-xhigh",
	}); err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	argsLine := strings.SplitN(readLog(t, logFile), "\n", 2)[0]
	if strings.Contains(argsLine, "--effort") {
		t.Errorf("empty Effort must omit --effort so model slugs encoding effort do not conflict:\n%s", argsLine)
	}
	if !strings.Contains(argsLine, "--model gemini-helium-xhigh") {
		t.Errorf("missing --model flag:\n%s", argsLine)
	}
}

func TestAgyStreamFilterDropsStepUpdatesAndCapsOversizeOutput(t *testing.T) {
	const resultEvent = `{"event":"result","result":{"status":"SUCCESS","structured_output":{"verdict":"ok"}}}`
	body := bigLines(`{"event":"step_update","step_update":{"step_type":"tool","output":"`, `"}}`, "30") +
		"\nprintf '%s\\n' '" + resultEvent + "'"
	bin, _ := fakeAgy(t, body)
	out, err := Agy{Bin: bin}.Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"})
	if err != nil || string(out) != `{"verdict":"ok"}` {
		t.Fatalf("Review() = %.200q, %v; want report, nil", out, err)
	}

	// Oversize result event still trips MaxOutputBytes and stops the process promptly.
	overBody := "trap '' PIPE\n{ " + bigLines(`{"event":"result","result":{"status":"SUCCESS","response":"`, `"}}`, "30") + "; } 2>/dev/null\nsleep 60"
	overBin, _ := fakeAgy(t, overBody)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := time.Now()
	_, err = Agy{Bin: overBin}.Review(ctx, Request{Workspace: t.TempDir(), Prompt: "p"})
	if err == nil || !strings.Contains(err.Error(), "wrote more than") {
		t.Fatalf("oversize Review() error = %v, want output limit error", err)
	}
	if d := time.Since(start); d > 15*time.Second {
		t.Errorf("oversize Review() took %v; process must be killed at the limit", d)
	}
}

func TestAgyStreamHandlesErrorStatusTransientAndResponseFallback(t *testing.T) {
	t.Run("error status fails", func(t *testing.T) {
		bin, _ := fakeAgy(t, `printf '%s\n' '{"event":"result","result":{"status":"ERROR","error":"bad model"}}'`)
		_, err := Agy{Bin: bin}.Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"})
		if err == nil || !strings.Contains(err.Error(), "bad model") {
			t.Fatalf("error = %v, want error containing 'bad model'", err)
		}
	})

	t.Run("quota error in result envelope is transient", func(t *testing.T) {
		bin, _ := fakeAgy(t, `printf '%s\n' '{"event":"result","result":{"status":"ERROR","error":"Quota exhausted; rate limit exceeded"}}'`)
		_, err := Agy{Bin: bin}.Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"})
		var te *TransientError
		if !errors.As(err, &te) {
			t.Fatalf("error = %v, want *TransientError", err)
		}
	})

	t.Run("falls back to unfenced response when structured_output is absent", func(t *testing.T) {
		const ev = `{"event":"result","result":{"status":"SUCCESS","response":"` + "```json" + `\n{\"verdict\":\"ok\"}\n` + "```" + `"}}`
		bin, _ := fakeAgy(t, "printf '%s\\n' '"+ev+"'")
		out, err := Agy{Bin: bin}.Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"})
		if err != nil || string(out) != `{"verdict":"ok"}` {
			t.Fatalf("Review() = %q, %v; want unfenced JSON, nil", out, err)
		}
	})
}

func extractLogLine(t *testing.T, log, prefix string) string {
	t.Helper()
	for _, line := range strings.Split(log, "\n") {
		if val, ok := strings.CutPrefix(line, prefix); ok {
			return val
		}
	}
	t.Fatalf("log missing line with prefix %q:\n%s", prefix, log)
	return ""
}
