package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeCLI(t *testing.T, name, body string) (bin, logFile string) {
	t.Helper()
	dir := t.TempDir()
	logFile = filepath.Join(dir, name+".log")
	bin = filepath.Join(dir, name)
	script := "#!/bin/sh\n" +
		"{\n" +
		"  printf 'ARGS: %s\\n' \"$*\"\n" +
		"  printf 'GH_TOKEN=%s\\n' \"$GH_TOKEN\"\n" +
		"  printf 'OPENAI_API_KEY=%s\\n' \"$OPENAI_API_KEY\"\n" +
		"  printf 'ANTHROPIC_API_KEY=%s\\n' \"$ANTHROPIC_API_KEY\"\n" +
		"  printf 'CURSOR_API_KEY=%s\\n' \"$CURSOR_API_KEY\"\n" +
		"  printf 'OPENDESIGN_API_KEY=%s\\n' \"$OPENDESIGN_API_KEY\"\n" +
		"  printf 'OPENCODE_CONFIG=%s\\n' \"$OPENCODE_CONFIG\"\n" +
		"  if [ -n \"$OPENCODE_CONFIG\" ] && [ -f \"$OPENCODE_CONFIG\" ]; then printf 'OPENCODE_CFG_BODY: %s\\n' \"$(cat \"$OPENCODE_CONFIG\")\"; fi\n" +
		"} > " + logFile + "\n" +
		body + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, logFile
}

func TestNewAndBinariesCoverAllSupportedEngines(t *testing.T) {
	for _, name := range Names() {
		e, err := New(name, "/bin/fake")
		if err != nil || e == nil {
			t.Errorf("New(%q) = %v, %v", name, e, err)
		}
		bins := Binaries(name)
		if name == "echo" && len(bins) != 0 {
			t.Errorf("Binaries(echo) = %v, want empty", bins)
		}
		if name != "echo" && len(bins) == 0 {
			t.Errorf("Binaries(%q) = empty, want candidate binaries", name)
		}
	}
	if _, err := New("bogus", ""); err == nil {
		t.Error("New(bogus) succeeded, want error")
	}
}

func TestCodexAdapterRunsReadOnlySandboxAndReadsOutputFile(t *testing.T) {
	t.Setenv("GH_TOKEN", "secret-gh-token")
	t.Setenv("OPENAI_API_KEY", "sk-test-openai")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-other")
	ws := t.TempDir()
	const wantJSON = `{"verdict":"clean","proof_tier":"unit","summary":[],"not_checked":[],"findings":[],"proof":[]}`
	body := `
stdin_data="$(cat)"
out=""
schema=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    --output-schema) schema="$2"; shift 2 ;;
    *) shift ;;
  esac
done
printf 'STDIN: %s\nSCHEMA_OK: %s\n' "$stdin_data" "$(test -s "$schema" && echo yes || echo no)" >> ` + "`dirname $0`/codex.log" + `
printf '%s\n' '` + wantJSON + `' > "$out"
`
	bin, logFile := fakeCLI(t, "codex", body)
	out, err := Codex{Bin: bin}.Review(context.Background(), Request{Workspace: ws, Prompt: "review diff", Model: "gpt-5-codex", Effort: "medium"})
	if err != nil {
		t.Fatalf("Codex.Review() error = %v", err)
	}
	if string(out) != wantJSON {
		t.Fatalf("output = %s, want %s", out, wantJSON)
	}
	logBytes, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	got := string(logBytes)
	for _, want := range []string{"exec --sandbox read-only", "--ephemeral", "-C " + ws, "-m gpt-5-codex", "GH_TOKEN=\n", "OPENAI_API_KEY=sk-test-openai\n", "ANTHROPIC_API_KEY=\n", "STDIN: review diff", "SCHEMA_OK: yes"} {
		if !strings.Contains(got, want) {
			t.Errorf("codex log missing %q:\n%s", want, got)
		}
	}
}

func TestClaudeAdapterEnforcesToolLimitsAndUnwrapsStructuredOutput(t *testing.T) {
	t.Setenv("GH_TOKEN", "secret-gh-token")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-secret")
	t.Setenv("CURSOR_API_KEY", "cur-secret")
	ws := t.TempDir()
	const report = `{"verdict":"clean","proof_tier":"unit","summary":[],"not_checked":[],"findings":[],"proof":[]}`
	envelope := `{"type":"result","structured_output":` + report + `,"result":"ignored prose"}`

	bin, logFile := fakeCLI(t, "claude", "cat >/dev/null; printf '%s\\n' '"+envelope+"'")
	// RunChecks=false, TrustWorkspace=false: Bash disabled, project settings ignored.
	out, err := Claude{Bin: bin}.Review(context.Background(), Request{Workspace: ws, Prompt: "check PR", Model: "sonnet"})
	if err != nil {
		t.Fatalf("Claude.Review() error = %v", err)
	}
	if string(out) != report {
		t.Fatalf("output = %s, want unwrapped structured_output %s", out, report)
	}
	got, _ := os.ReadFile(logFile)
	for _, want := range []string{"--print", "--output-format json", "--permission-mode plan", "--tools Read,Grep,Glob", "Bash", "--setting-sources user", "GH_TOKEN=\n", "ANTHROPIC_API_KEY=sk-ant-secret\n", "CURSOR_API_KEY=\n"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("claude log missing %q:\n%s", want, got)
		}
	}

	// RunChecks=true, TrustWorkspace=true: Bash allowed (not in disallowed-tools), writes still denied.
	cl := Claude{Bin: bin}
	if _, err := cl.Review(context.Background(), Request{Workspace: ws, Prompt: "check PR", RunChecks: true, TrustWorkspace: true}); err != nil {
		t.Fatalf("Claude.Review(RunChecks=true) error = %v", err)
	}
	got2, _ := os.ReadFile(logFile)
	if strings.Contains(string(got2), "--setting-sources user") || strings.Contains(string(got2), "Bash") {
		t.Errorf("RunChecks=true/TrustWorkspace=true should allow Bash and workspace rules:\n%s", got2)
	}
	if !strings.Contains(string(got2), "--disallowed-tools Write,Edit,NotebookEdit,WebFetch,WebSearch") {
		t.Errorf("RunChecks=true must still deny write/web tools:\n%s", got2)
	}
}

func TestOpenCodeCursorAndPiAdapters(t *testing.T) {
	t.Setenv("GH_TOKEN", "secret-gh-token")
	t.Setenv("OPENAI_API_KEY", "sk-openai-other")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-secret")
	t.Setenv("CURSOR_API_KEY", "cur-secret")
	ws := t.TempDir()
	const report = `{"verdict":"clean","proof_tier":"unit","summary":[],"not_checked":[],"findings":[],"proof":[]}`

	// OpenCode: injects read-only OPENCODE_CONFIG, passes prompt on stdin (not argv), unwraps NDJSON stream.
	ocStream, _ := json.Marshal(map[string]any{"type": "text", "part": map[string]any{"type": "text", "text": report}})
	ocBin, ocLog := fakeCLI(t, "opencode", "printf 'STDIN: %s\\n' \"$(cat)\" >> \"$(dirname \"$0\")/opencode.log\"; printf '%s\\n' '"+string(ocStream)+"'")
	out, err := OpenCode{Bin: ocBin}.Review(context.Background(), Request{Workspace: ws, Prompt: "secret-diff-prompt", Model: "anthropic/claude-sonnet"})
	if err != nil || string(out) != report {
		t.Fatalf("OpenCode.Review() = %q, %v; want %q, nil", out, err, report)
	}
	logBytes, _ := os.ReadFile(ocLog)
	if strings.Contains(strings.Split(string(logBytes), "\n")[0], "secret-diff-prompt") {
		t.Errorf("opencode must pass prompt on stdin, not argv:\n%s", logBytes)
	}
	if strings.Contains(string(logBytes), "--archived") {
		t.Errorf("opencode must not pass --archived (rejected by opencode v2.2.x):\n%s", logBytes)
	}
	for _, want := range []string{"run --standalone --format json -m anthropic/claude-sonnet", "GH_TOKEN=\n", "ANTHROPIC_API_KEY=sk-ant-secret\n", "OPENAI_API_KEY=\n", "CURSOR_API_KEY=\n", "STDIN: secret-diff-prompt", `"write":"deny"`, `"bash":"deny"`} {
		if !strings.Contains(string(logBytes), want) {
			t.Errorf("opencode log missing %q:\n%s", want, logBytes)
		}
	}

	// Cursor: plan mode + sandbox enabled + prompt on stdin (not argv) + unwraps result field.
	curEnv, _ := json.Marshal(map[string]any{"result": report})
	curBin, curLog := fakeCLI(t, "cursor-agent", "printf 'STDIN: %s\\n' \"$(cat)\" >> \"$(dirname \"$0\")/cursor-agent.log\"; printf '%s\\n' '"+string(curEnv)+"'")
	out, err = Cursor{Bin: curBin}.Review(context.Background(), Request{Workspace: ws, Prompt: "secret-diff-prompt", Model: "gpt-5"})
	if err != nil || string(out) != report {
		t.Fatalf("Cursor.Review() = %q, %v; want %q, nil", out, err, report)
	}
	curBytes, _ := os.ReadFile(curLog)
	if strings.Contains(strings.Split(string(curBytes), "\n")[0], "secret-diff-prompt") {
		t.Errorf("cursor must pass prompt on stdin, not argv:\n%s", curBytes)
	}
	for _, want := range []string{"--print --mode plan --sandbox enabled --output-format json --workspace " + ws, "--model gpt-5", "GH_TOKEN=\n", "CURSOR_API_KEY=cur-secret\n", "ANTHROPIC_API_KEY=\n", "STDIN: secret-diff-prompt"} {
		if !strings.Contains(string(curBytes), want) {
			t.Errorf("cursor log missing %q:\n%s", want, curBytes)
		}
	}
	if strings.Contains(string(curBytes), "--trust") {
		t.Errorf("cursor should not pass --trust when TrustWorkspace=false:\n%s", curBytes)
	}

	// Pi: read-only tools when RunChecks=false, prompt on stdin (not argv), surfaces transient rate limit.
	piBin, piLog := fakeCLI(t, "pi", "printf 'STDIN: %s\\n' \"$(cat)\" >> \"$(dirname \"$0\")/pi.log\"; printf '%s\\n' '"+report+"'")
	out, err = Pi{Bin: piBin}.Review(context.Background(), Request{Workspace: ws, Prompt: "secret-diff-prompt", Model: "sonnet"})
	if err != nil || string(out) != report {
		t.Fatalf("Pi.Review() = %q, %v; want %q, nil", out, err, report)
	}
	piBytes, _ := os.ReadFile(piLog)
	if strings.Contains(strings.Split(string(piBytes), "\n")[0], "secret-diff-prompt") {
		t.Errorf("pi must pass prompt on stdin, not argv:\n%s", piBytes)
	}
	for _, want := range []string{"-p --no-session --tools read,grep,find,ls", "--model sonnet", "GH_TOKEN=\n", "ANTHROPIC_API_KEY=\n", "OPENAI_API_KEY=\n", "STDIN: secret-diff-prompt"} {
		if !strings.Contains(string(piBytes), want) {
			t.Errorf("pi log missing %q:\n%s", want, piBytes)
		}
	}
	rlBin, _ := fakeCLI(t, "pi", "echo 'HTTP 429 rate limit exceeded' >&2; exit 1")
	_, err = Pi{Bin: rlBin}.Review(context.Background(), Request{Workspace: ws, Prompt: "check"})
	var te *TransientError
	if !errors.As(err, &te) {
		t.Fatalf("Pi rate limit error = %v, want *TransientError", err)
	}
}

func TestOpenCodeForwardsOpenDesignProviderPrefixOnly(t *testing.T) {
	t.Setenv("GH_TOKEN", "secret-gh-token")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-other")
	t.Setenv("OPENAI_API_KEY", "sk-openai-other")
	t.Setenv("OPENDESIGN_API_KEY", "sk-od-secret")
	ws := t.TempDir()
	const report = `{"verdict":"clean","proof_tier":"unit","summary":[],"not_checked":[],"findings":[],"proof":[]}`
	ocStream, _ := json.Marshal(map[string]any{"type": "text", "part": map[string]any{"type": "text", "text": report}})
	bin, logFile := fakeCLI(t, "opencode", "cat >/dev/null; printf '%s\\n' '"+string(ocStream)+"'")
	out, err := OpenCode{Bin: bin}.Review(context.Background(), Request{
		Workspace: ws,
		Prompt:    "check PR",
		Model:     "opendesign/deepseek-v4.1-flash",
	})
	if err != nil || string(out) != report {
		t.Fatalf("OpenCode.Review() = %q, %v; want %q, nil", out, err, report)
	}
	got, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"-m opendesign/deepseek-v4.1-flash",
		"OPENDESIGN_API_KEY=sk-od-secret\n",
		"GH_TOKEN=\n",
		"ANTHROPIC_API_KEY=\n",
		"OPENAI_API_KEY=\n",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("opencode log missing %q:\n%s", want, got)
		}
	}
}
