package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Agy runs the Antigravity CLI (`agy`) headless in stream-json mode with an
// embedded server, OS terminal sandboxing, session-only read-only settings, and
// native JSON schema enforcement.
type Agy struct {
	// Bin is the agy executable. Empty means "agy" from PATH.
	Bin string
}

type agySettings struct {
	AgentMode               string         `json:"agentMode"`
	ToolPermission          string         `json:"toolPermission"`
	EnableTerminalSandbox   bool           `json:"enableTerminalSandbox"`
	AllowNonWorkspaceAccess bool           `json:"allowNonWorkspaceAccess"`
	TrustedWorkspaces       []string       `json:"trustedWorkspaces,omitempty"`
	Permissions             agyPermissions `json:"permissions"`
}

type agyPermissions struct {
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny"`
}

// Review runs `agy --no-server --sandbox --input-format stream-json --output-format stream-json`
// against req.Workspace and extracts the schema-enforced report from its final
// result event.
func (a Agy) Review(ctx context.Context, req Request) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "reviewd-agy-")
	if err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}
	defer os.RemoveAll(tmp)

	schema, err := schemaForProofIDs(req.ProofIDs)
	if err != nil {
		return nil, err
	}
	schemaFile := filepath.Join(tmp, "report.schema.json")
	if err := os.WriteFile(schemaFile, schema, 0o600); err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}

	settingsBytes, err := json.Marshal(buildAgySettings(req))
	if err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}
	settingsFile := filepath.Join(tmp, "settings.json")
	if err := os.WriteFile(settingsFile, settingsBytes, 0o600); err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}

	stdinBytes, err := encodeAgyPrompt(req.Prompt)
	if err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}

	args := []string{
		"--no-server",
		"--sandbox",
		"--disable-slash-commands",
		"--settings", settingsFile,
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--json-schema", schemaFile,
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	// Only pass --effort when explicitly configured; agy model slugs such as
	// "gemini-helium-xhigh" encode effort and reject a conflicting --effort flag.
	if req.Effort != "" {
		args = append(args, "--effort", req.Effort)
	}

	bin := a.Bin
	if bin == "" {
		bin = "agy"
	}
	extraEnv := append(agyAuthEnv(), limitEnv(req)...)
	stdout, err := runSubprocess(ctx, runSpec{
		name:        "agy",
		bin:         bin,
		args:        args,
		dir:         req.Workspace,
		stdin:       bytes.NewReader(stdinBytes),
		envPrefixes: []string{"AGY_", "GEMINI_"},
		extraEnv:    extraEnv,
		stdout:      newEventFilterWith(discardAgyEvent),
	})
	if err != nil {
		return nil, err
	}
	return extractAgyStreamResult(stdout)
}

func buildAgySettings(req Request) agySettings {
	deny := []string{
		"write_file(*)",
		"read_url(*)",
		"execute_url(*)",
		"download_url(*)",
		"mcp(*)",
	}
	if !req.RunChecks {
		deny = append(deny, "command(*)")
	}
	var allow []string
	if req.RunChecks && req.GoModCache != "" {
		allow = append(allow, "read_file("+req.GoModCache+")")
	}
	var trusted []string
	if req.TrustWorkspace && req.Workspace != "" {
		trusted = []string{req.Workspace}
	}
	return agySettings{
		AgentMode:               "",
		ToolPermission:          "proceed-in-sandbox",
		EnableTerminalSandbox:   true,
		AllowNonWorkspaceAccess: false,
		TrustedWorkspaces:       trusted,
		Permissions: agyPermissions{
			Allow: allow,
			Deny:  deny,
		},
	}
}

func encodeAgyPrompt(prompt string) ([]byte, error) {
	type message struct {
		Content string `json:"content"`
	}
	type userEvent struct {
		Event   string  `json:"event"`
		Message message `json:"message"`
	}
	b, err := json.Marshal(userEvent{
		Event:   "user",
		Message: message{Content: prompt},
	})
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// agyAuthEnv forwards non-secret session indicators needed by agy to reach its
// cached OAuth credentials on Linux: D-Bus/runtime dir for desktop Secret
// Service keyrings, and SSH_* variables for SSH file-store logins.
func agyAuthEnv() []string {
	names := []string{
		"DBUS_SESSION_BUS_ADDRESS",
		"XDG_RUNTIME_DIR",
		"SSH_TTY",
		"SSH_CONNECTION",
		"SSH_CLIENT",
	}
	var env []string
	for _, name := range names {
		if v := os.Getenv(name); v != "" {
			env = append(env, name+"="+v)
		}
	}
	return env
}

func discardAgyEvent(line []byte) bool {
	var ev struct {
		Event string `json:"event"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return false
	}
	return ev.Event == "init" || ev.Event == "step_update"
}

type agyResultPayload struct {
	Status           string          `json:"status"`
	Response         string          `json:"response"`
	Error            string          `json:"error"`
	StructuredOutput json.RawMessage `json:"structured_output"`
}

func extractAgyStreamResult(raw []byte) ([]byte, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}
	var last *agyResultPayload
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var ev struct {
			Event  string            `json:"event"`
			Result *agyResultPayload `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if ev.Event == "result" && ev.Result != nil {
			last = ev.Result
		}
	}
	if last == nil {
		return extractStructuredOrResult([]byte(trimmed)), nil
	}
	if last.Status != "" && last.Status != "SUCCESS" {
		detail := strings.TrimSpace(last.Error)
		if detail == "" {
			detail = last.Status
		}
		msg := fmt.Sprintf("engine: agy: status %s: %s", last.Status, detail)
		if after, ok := classifyTransient(detail, time.Now()); ok {
			return nil, &TransientError{RetryAfter: after, Msg: msg}
		}
		return nil, errors.New(msg)
	}
	if len(last.StructuredOutput) > 0 && string(last.StructuredOutput) != "null" {
		return []byte(strings.TrimSpace(string(last.StructuredOutput))), nil
	}
	if resp := strings.TrimSpace(last.Response); resp != "" {
		return []byte(unfence(resp)), nil
	}
	return nil, nil
}
