package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// OpenCode runs OpenCode (`opencode run`) headless in standalone mode with a
// temporary read-only permission config injected via OPENCODE_CONFIG.
type OpenCode struct {
	// Bin is the opencode executable. Empty means "opencode" from PATH.
	Bin string
}

// Review runs `opencode run --standalone --format json` against req.Workspace
// and extracts the assistant report from its JSON stream.
func (o OpenCode) Review(ctx context.Context, req Request) ([]byte, error) {
	return o.run(ctx, req.Workspace, req.Model, req.Prompt, req.ProofIDs, req.RunChecks, limitEnv(req))
}

// Repair runs a single-turn read-only `opencode run --standalone --format json`
// pass with shell execution unconditionally denied so the engine can only fix
// JSON formatting or complete omitted proof rows from its prior output.
func (o OpenCode) Repair(ctx context.Context, req RepairRequest) ([]byte, error) {
	return o.run(ctx, req.Workspace, req.Model, req.Prompt, req.ProofIDs, false, nil)
}

func (o OpenCode) run(ctx context.Context, workspace, model, prompt string, proofIDs []string, allowBash bool, extraEnv []string) ([]byte, error) {
	schema, err := schemaForProofIDs(proofIDs)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "reviewd-opencode-")
	if err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}
	defer os.RemoveAll(tmp)

	perms := map[string]string{
		"edit":      "deny",
		"write":     "deny",
		"patch":     "deny",
		"webfetch":  "deny",
		"websearch": "deny",
	}
	if !allowBash {
		perms["bash"] = "deny"
	}
	cfgBytes, err := json.Marshal(map[string]any{"permission": perms})
	if err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}
	cfgFile := filepath.Join(tmp, "opencode.json")
	if err := os.WriteFile(cfgFile, cfgBytes, 0o600); err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}

	args := []string{"run", "--standalone", "--format", "json"}
	if model != "" {
		args = append(args, "-m", model)
	}

	bin := o.Bin
	if bin == "" {
		bin = "opencode"
	}
	prefixes := []string{"OPENCODE_"}
	if p := modelProviderPrefix(model); p != "" {
		prefixes = append(prefixes, p)
	}
	env := append(slices.Clone(extraEnv), "OPENCODE_CONFIG="+cfgFile)
	stdout, err := runSubprocess(ctx, runSpec{
		name:        "opencode",
		bin:         bin,
		args:        args,
		dir:         workspace,
		stdin:       strings.NewReader(prompt + schemaNote + string(schema)),
		envPrefixes: prefixes,
		extraEnv:    env,
		stdout:      newEventFilter(),
	})
	if err != nil {
		return nil, err
	}
	return extractOpenCodeJSONStream(stdout), nil
}

var _ Repairer = OpenCode{}
