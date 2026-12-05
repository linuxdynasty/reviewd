package engine

import (
	"context"
	"strings"
)

// Pi runs the Pi coding agent CLI (`pi -p`) headless with ephemeral sessions
// and read-only tool selection (adding bash only when Request.RunChecks is true).
type Pi struct {
	// Bin is the pi executable. Empty means "pi" from PATH.
	Bin string
}

// Review runs `pi -p --no-session` against req.Workspace with write tools
// omitted and returns its stdout report.
func (p Pi) Review(ctx context.Context, req Request) ([]byte, error) {
	schema, err := schemaForProofIDs(req.ProofIDs)
	if err != nil {
		return nil, err
	}
	tools := "read,grep,find,ls"
	if req.RunChecks {
		tools = "read,grep,find,ls,bash"
	}
	effort := req.Effort
	if effort == "" {
		effort = "high"
	}
	args := []string{
		"-p",
		"--no-session",
		"--tools", tools,
		"--thinking", effort,
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}

	bin := p.Bin
	if bin == "" {
		bin = "pi"
	}
	prefixes := []string{"PI_"}
	if p := modelProviderPrefix(req.Model); p != "" {
		prefixes = append(prefixes, p)
	}
	return runSubprocess(ctx, runSpec{
		name:        "pi",
		bin:         bin,
		args:        args,
		dir:         req.Workspace,
		stdin:       strings.NewReader(req.Prompt + schemaNote + string(schema)),
		envPrefixes: prefixes,
		extraEnv:    limitEnv(req),
	})
}
