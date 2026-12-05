package engine

import (
	"context"
	"strings"
)

// Cursor runs Cursor Agent (`cursor-agent` / `agent`) headless in read-only
// plan mode with sandboxing enabled.
type Cursor struct {
	// Bin is the cursor-agent (or agent) executable. Empty defaults to "cursor-agent".
	Bin string
}

// Review runs `cursor-agent --print --mode plan --sandbox enabled` against
// req.Workspace and extracts the JSON report from its output envelope.
func (c Cursor) Review(ctx context.Context, req Request) ([]byte, error) {
	schema, err := schemaForProofIDs(req.ProofIDs)
	if err != nil {
		return nil, err
	}
	args := []string{
		"--print",
		"--mode", "plan",
		"--sandbox", "enabled",
		"--output-format", "json",
		"--workspace", req.Workspace,
	}
	if req.TrustWorkspace {
		args = append(args, "--trust")
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}

	bin := c.Bin
	if bin == "" {
		bin = "cursor-agent"
	}
	stdout, err := runSubprocess(ctx, runSpec{
		name:        "cursor",
		bin:         bin,
		args:        args,
		dir:         req.Workspace,
		stdin:       strings.NewReader(req.Prompt + schemaNote + string(schema)),
		envPrefixes: []string{"CURSOR_"},
		extraEnv:    limitEnv(req),
	})
	if err != nil {
		return nil, err
	}
	return extractStructuredOrResult(stdout), nil
}
