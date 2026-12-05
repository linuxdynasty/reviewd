package engine

import (
	"context"
	"strings"
)

// Claude runs Claude Code (`claude --print`) headless with native JSON schema
// validation and write tools disabled. When Request.RunChecks is false, shell
// execution is disabled as well.
type Claude struct {
	// Bin is the claude executable. Empty means "claude" from PATH.
	Bin string
}

// Review runs `claude --print` against req.Workspace and unwraps its
// structured JSON report.
func (c Claude) Review(ctx context.Context, req Request) ([]byte, error) {
	schema, err := schemaForProofIDs(req.ProofIDs)
	if err != nil {
		return nil, err
	}
	effort := req.Effort
	if effort == "" {
		effort = "high"
	}
	args := []string{
		"--print",
		"--output-format", "json",
		"--no-session-persistence",
		"--permission-mode", "plan",
		"--effort", effort,
		"--json-schema", strings.TrimSpace(string(schema)),
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.RunChecks {
		args = append(args, "--disallowed-tools", "Write,Edit,NotebookEdit,WebFetch,WebSearch")
	} else {
		args = append(args,
			"--tools", "Read,Grep,Glob",
			"--disallowed-tools", "Write,Edit,NotebookEdit,Bash,WebFetch,WebSearch",
		)
	}
	if !req.TrustWorkspace {
		args = append(args, "--setting-sources", "user")
	}

	bin := c.Bin
	if bin == "" {
		bin = "claude"
	}
	stdout, err := runSubprocess(ctx, runSpec{
		name:        "claude",
		bin:         bin,
		args:        args,
		dir:         req.Workspace,
		stdin:       strings.NewReader(req.Prompt),
		envPrefixes: []string{"CLAUDE_", "ANTHROPIC_"},
		extraEnv:    limitEnv(req),
	})
	if err != nil {
		return nil, err
	}
	return extractStructuredOrResult(stdout), nil
}
