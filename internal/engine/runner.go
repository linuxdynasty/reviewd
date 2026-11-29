package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// runSpec describes one headless engine subprocess invocation.
type runSpec struct {
	name        string
	bin         string
	args        []string
	dir         string
	stdin       io.Reader
	envPrefixes []string
	extraEnv    []string
}

// runSubprocess executes an engine CLI with process-group isolation, output
// byte capping, allowlisted environment variables, and transient rate-limit
// classification.
func runSubprocess(ctx context.Context, spec runSpec) ([]byte, error) {
	cmd := exec.CommandContext(ctx, spec.bin, spec.args...)
	cmd.Env = append(engineEnv(spec.envPrefixes...), spec.extraEnv...)
	cmd.Dir = spec.dir
	cmd.Stdin = spec.stdin
	// Run in its own process group and kill the whole group on cancel, so a
	// shell the model started cannot outlive a timed-out review.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var stdout limitedBuffer
	stdout.limit = MaxOutputBytes
	var stderr tailBuffer
	stderr.keep = stderrTail
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("engine: %s stopped: %w", spec.name, ctx.Err())
		}
		if stdout.overflow {
			return nil, fmt.Errorf("engine: %s wrote more than %d bytes", spec.name, MaxOutputBytes)
		}
		msg := fmt.Sprintf("engine: %s: %v: %s", spec.name, err, strings.TrimSpace(stderr.String()))
		if after, ok := classifyTransient(stderr.String(), time.Now()); ok {
			return nil, &TransientError{RetryAfter: after, Msg: msg}
		}
		return nil, errors.New(msg)
	}
	return []byte(strings.TrimSpace(stdout.String())), nil
}

// engineEnv passes the engine only base POSIX/XDG variables and variables whose
// name starts with one of extraPrefixes (the engine's own config/auth prefixes).
// GitHub tokens, AWS credentials, and every other unrelated credential stay out.
func engineEnv(extraPrefixes ...string) []string {
	exact := map[string]bool{
		"PATH": true, "HOME": true, "TMPDIR": true, "LANG": true, "LC_ALL": true,
		"USER": true, "LOGNAME": true, "TERM": true, "SHELL": true,
		"XDG_CONFIG_HOME": true, "XDG_DATA_HOME": true, "XDG_STATE_HOME": true, "XDG_CACHE_HOME": true,
	}
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if exact[name] {
			env = append(env, kv)
			continue
		}
		for _, p := range extraPrefixes {
			if strings.HasPrefix(name, p) {
				env = append(env, kv)
				break
			}
		}
	}
	return env
}

// modelProviderPrefix returns the single provider env-var prefix corresponding
// to a "provider/model" identifier (for multi-provider CLIs like opencode and
// pi), or "" when no known provider prefix is named so unrelated keys stay out.
func modelProviderPrefix(model string) string {
	prov, _, ok := strings.Cut(strings.ToLower(strings.TrimSpace(model)), "/")
	if !ok {
		return ""
	}
	switch prov {
	case "anthropic":
		return "ANTHROPIC_"
	case "openai":
		return "OPENAI_"
	case "google", "gemini":
		return "GEMINI_"
	case "openrouter":
		return "OPENROUTER_"
	case "xai":
		return "XAI_"
	case "groq":
		return "GROQ_"
	case "mistral":
		return "MISTRAL_"
	case "deepseek":
		return "DEEPSEEK_"
	default:
		return ""
	}
}

// extractStructuredOrResult unwraps a single-object JSON envelope returned by
// CLIs like `claude --output-format json` or `cursor-agent --output-format json`.
// It prefers a non-null `structured_output` object, then a string `result`
// field, and otherwise returns raw unchanged so findings.ParseAll can inspect it.
func extractStructuredOrResult(raw []byte) []byte {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}
	var env struct {
		StructuredOutput json.RawMessage `json:"structured_output"`
		Result           json.RawMessage `json:"result"`
		Verdict          json.RawMessage `json:"verdict"`
	}
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		return []byte(trimmed)
	}
	// Already a direct report JSON object.
	if len(env.Verdict) > 0 && string(env.Verdict) != "null" {
		return []byte(trimmed)
	}
	if len(env.StructuredOutput) > 0 && string(env.StructuredOutput) != "null" {
		return []byte(strings.TrimSpace(string(env.StructuredOutput)))
	}
	if len(env.Result) > 0 && string(env.Result) != "null" {
		var s string
		if err := json.Unmarshal(env.Result, &s); err == nil {
			return []byte(strings.TrimSpace(s))
		}
		return []byte(strings.TrimSpace(string(env.Result)))
	}
	return []byte(trimmed)
}

// extractOpenCodeJSONStream collects assistant text blocks from `opencode run
// --format json` NDJSON output. If stdout is already plain JSON or plain text,
// it falls back to returning it directly.
func extractOpenCodeJSONStream(raw []byte) []byte {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}
	var parts []string
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var ev struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Part struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"part"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		switch {
		case ev.Part.Text != "" && (ev.Type == "text" || ev.Part.Type == "text" || ev.Type == ""):
			parts = append(parts, ev.Part.Text)
		case ev.Text != "" && (ev.Type == "text" || ev.Type == "message"):
			parts = append(parts, ev.Text)
		}
	}
	if len(parts) > 0 {
		return []byte(strings.TrimSpace(strings.Join(parts, "\n")))
	}
	return []byte(trimmed)
}
