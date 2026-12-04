package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// OpenCode runs OpenCode (`opencode run`) headless in standalone mode with a
// temporary read-only permission config injected via OPENCODE_CONFIG.
type OpenCode struct {
	// Bin is the opencode executable. Empty means "opencode" from PATH.
	Bin string
}

// schemaNote introduces the report schema in the prompt, because opencode has
// no flag that takes one.
const schemaNote = "\n\n# Report schema\n\nYour final message is one JSON object matching this JSON Schema exactly, with " +
	"no other field names, no code fence and no other text. In `proof`, the id from " +
	"`packet/proof.md` goes in `requirement`.\n\n"

// Review runs `opencode run --standalone --format json` against req.Workspace
// and extracts the assistant report from its JSON stream.
func (o OpenCode) Review(ctx context.Context, req Request) ([]byte, error) {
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
	if !req.RunChecks {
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
	if req.Model != "" {
		args = append(args, "-m", req.Model)
	}

	bin := o.Bin
	if bin == "" {
		bin = "opencode"
	}
	prefixes := []string{"OPENCODE_"}
	if p := modelProviderPrefix(req.Model); p != "" {
		prefixes = append(prefixes, p)
	}
	stdout, err := runSubprocess(ctx, runSpec{
		name:        "opencode",
		bin:         bin,
		args:        args,
		dir:         req.Workspace,
		stdin:       strings.NewReader(req.Prompt + schemaNote + string(reportSchema)),
		envPrefixes: prefixes,
		extraEnv:    append(limitEnv(req), "OPENCODE_CONFIG="+cfgFile),
		stdout:      newEventFilter(),
	})
	if err != nil {
		return nil, err
	}
	return extractOpenCodeJSONStream(stdout), nil
}
