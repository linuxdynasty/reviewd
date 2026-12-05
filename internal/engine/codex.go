package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Codex runs the OpenAI Codex CLI (`codex exec`) headless in read-only sandbox
// mode with native JSON schema enforcement and ephemeral sessions.
type Codex struct {
	// Bin is the codex executable. Empty means "codex" from PATH.
	Bin string
}

// Review runs `codex exec --sandbox read-only` against req.Workspace and
// returns its schema-shaped JSON report.
func (c Codex) Review(ctx context.Context, req Request) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "reviewd-codex-")
	if err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}
	defer os.RemoveAll(tmp)
	schemaFile := filepath.Join(tmp, "report.schema.json")
	outFile := filepath.Join(tmp, "last-message.json")
	schema, err := schemaForProofIDs(req.ProofIDs)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(schemaFile, schema, 0o600); err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}

	effort := req.Effort
	if effort == "" {
		effort = "high"
	}
	args := []string{
		"exec",
		"--sandbox", "read-only",
		"--ephemeral",
		"--skip-git-repo-check",
		"-C", req.Workspace,
		"--output-schema", schemaFile,
		"-o", outFile,
		"-c", fmt.Sprintf("model_reasoning_effort=%q", effort),
	}
	if req.Model != "" {
		args = append(args, "-m", req.Model)
	}
	args = append(args, "-")

	bin := c.Bin
	if bin == "" {
		bin = "codex"
	}
	stdout, err := runSubprocess(ctx, runSpec{
		name:        "codex",
		bin:         bin,
		args:        args,
		dir:         req.Workspace,
		stdin:       strings.NewReader(req.Prompt),
		envPrefixes: []string{"CODEX_", "OPENAI_"},
		extraEnv:    limitEnv(req),
	})
	if err != nil {
		return nil, err
	}
	if data, err := os.ReadFile(outFile); err == nil {
		if trimmed := strings.TrimSpace(string(data)); trimmed != "" {
			return []byte(trimmed), nil
		}
	}
	return stdout, nil
}
