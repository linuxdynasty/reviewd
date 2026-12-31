// Package engine runs a reviewer engine against a prepared checkout and returns
// its raw JSON report. The engine is a subprocess: it gets read access to one
// workspace directory, no GitHub credential, and a schema its answer must
// follow. reviewd validates whatever comes back; nothing here is trusted.
//
// Only macOS and Linux are supported.
package engine

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// MaxOutputBytes bounds the engine output reviewd will read.
const MaxOutputBytes = 1 << 20

const stderrTail = 4096

//go:embed report.schema.json
var reportSchema []byte

// Request is one review for an engine to perform.
type Request struct {
	// Workspace is the only directory the engine may read.
	Workspace string
	// Prompt is the complete review instruction.
	Prompt string
	// Model is the engine-specific model id; empty means the engine default.
	Model string
	// Effort is the reasoning effort; empty means "high". Engines without a
	// standalone effort CLI flag (opencode, cursor) ignore this field and
	// configure reasoning effort through Model (e.g. provider/model#variant or
	// model[effort=high]).
	Effort string
	// TrustWorkspace lets the engine load the rules and skills found at the
	// workspace root. Set it only when everything at that root came from the
	// base branch; never for a root the pull request could have written to.
	TrustWorkspace bool
	// RunChecks allows engines with tool-level shell controls (agy, claude,
	// opencode, pi) to keep shell execution enabled for running tests and build
	// checks. When false, those engines disable shell execution completely.
	RunChecks bool
	// MaxProcs, when positive, is set as GOMAXPROCS in the engine's
	// environment, so the Go builds and tests its shell starts share the host
	// with the other reviews. It does not bound other toolchains.
	MaxProcs int
	// GoModCache, when non-empty, is set as GOMODCACHE in the engine's
	// environment, pointing at a shared read-only module cache prepared from
	// the base branch.
	GoModCache string
	// GoCache, when non-empty, is set as GOCACHE in the engine's environment,
	// pointing at a per-review copy-on-write build cache inside the scratch
	// directory.
	GoCache string
	// ProofIDs are the proof requirement ids this change owes, including
	// custom ones. Model engines constrain the report JSON schema's proof
	// requirement enum and description to these ids; echo emits one missing row
	// per id.
	ProofIDs []string
}

// Engine produces a JSON report for a request.
type Engine interface {
	Review(ctx context.Context, req Request) ([]byte, error)
}

// RepairRequest asks a non-schema engine to fix a minor JSON formatting
// error or omitted proof rows in its own prior output without re-running
// the full review.
type RepairRequest struct {
	// Workspace is the only directory the engine may read.
	Workspace string
	// Model is the engine-specific model id; empty means the engine default.
	Model string
	// ProofIDs constrains the report schema's proof requirement enum.
	ProofIDs []string
	// Prompt is the tightly-bounded single-turn repair instruction built by reviewd.
	Prompt string
}

// Repairer is an optional capability implemented by engines that lack
// native JSON output-schema enforcement (such as OpenCode).
type Repairer interface {
	// Repair runs a bounded read-only repair pass and returns the repaired raw
	// JSON report. Implementations must never allow shell execution.
	Repair(ctx context.Context, req RepairRequest) ([]byte, error)
}

// Names lists the supported engine names.
func Names() []string {
	return []string{"muse", "codex", "claude", "opencode", "cursor", "pi", "agy", "echo"}
}

// Binaries returns the candidate CLI executable names for engine name, in
// preference order, or nil for built-in engines that run no external binary.
func Binaries(name string) []string {
	switch name {
	case "muse":
		return []string{"muse"}
	case "codex":
		return []string{"codex"}
	case "claude":
		return []string{"claude"}
	case "opencode":
		return []string{"opencode"}
	case "cursor":
		return []string{"cursor-agent", "agent"}
	case "pi":
		return []string{"pi"}
	case "agy":
		return []string{"agy"}
	default:
		return nil
	}
}

// ShellSandboxed reports whether reviewd starts the shell of the engine called
// name in a sandbox with the network closed: muse with its restricted sandbox
// network, codex in its read-only sandbox, and agy with its OS terminal sandbox
// and read_url(*) denied, as their vendors document. Every other name is false.
// Cursor is started with its sandbox enabled, but reviewd sets no network
// policy for it, so it is not counted.
func ShellSandboxed(name string) bool {
	return name == "muse" || name == "codex" || name == "agy"
}

// New returns the engine called name. bin is the path to its executable and
// may be empty to search PATH.
func New(name, bin string) (Engine, error) {
	switch name {
	case "muse":
		return Muse{Bin: bin}, nil
	case "codex":
		return Codex{Bin: bin}, nil
	case "claude":
		return Claude{Bin: bin}, nil
	case "opencode":
		return OpenCode{Bin: bin}, nil
	case "cursor":
		return Cursor{Bin: bin}, nil
	case "pi":
		return Pi{Bin: bin}, nil
	case "agy":
		return Agy{Bin: bin}, nil
	case "echo":
		return Echo{}, nil
	}
	return nil, fmt.Errorf("engine: unsupported engine %q (supported: %s)", name, strings.Join(Names(), ", "))
}

// Echo returns a placeholder report without running anything. It exercises the
// rest of the pipeline in tests and dry runs.
type Echo struct {
	// Report, when non-nil, is returned as is. Otherwise a placeholder is built
	// for the request.
	Report []byte
}

// Review returns Report, or the placeholder report for req.
func (e Echo) Review(_ context.Context, req Request) ([]byte, error) {
	if e.Report != nil {
		return e.Report, nil
	}
	return echoReport(req.ProofIDs), nil
}

// echoReport builds the echo engine's placeholder JSON report. It accounts for
// every catalog proof requirement, and every other id in required, with status
// "missing", so dry runs and pipeline tests post a non-all-clear review instead
// of failing as an engine formatting omission.
func echoReport(required []string) []byte {
	type proofRow struct {
		Requirement string `json:"requirement"`
		Status      string `json:"status"`
		Evidence    string `json:"evidence"`
	}
	type report struct {
		Verdict    string     `json:"verdict"`
		ProofTier  string     `json:"proof_tier"`
		Summary    []string   `json:"summary"`
		NotChecked []string   `json:"not_checked"`
		Findings   []struct{} `json:"findings"`
		Proof      []proofRow `json:"proof"`
	}
	ids := proofreq.AllIDs()
	for _, id := range required {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	proof := make([]proofRow, len(ids))
	for i, id := range ids {
		proof[i] = proofRow{
			Requirement: id,
			Status:      "missing",
			Evidence:    "echo engine: no review was performed",
		}
	}
	b, err := json.Marshal(report{
		Verdict:    "echo engine: no review was performed",
		ProofTier:  "none",
		Summary:    []string{},
		NotChecked: []string{"everything"},
		Findings:   []struct{}{},
		Proof:      proof,
	})
	if err != nil {
		panic("engine: marshal echo report: " + err.Error())
	}
	return b
}

// Muse runs the Muse CLI headless with its file-write tool disabled and its
// shell sandboxed. The shell can still write the workspace and /tmp.
type Muse struct {
	// Bin is the muse executable. Empty means "muse" from PATH.
	Bin string
}

// Review runs `muse exec` and returns its stdout. The model's file-write tool is
// disabled, Muse's shell sandbox stays on, and the shell's network is
// restricted. The shell can still write the workspace and /tmp, so nothing the
// engine leaves in the workspace is trusted afterwards. The workspace is trusted, so Muse loads its
// rules and skills, only if the caller says everything at its root came from
// the base branch (Request.TrustWorkspace); the pull request's own files sit in
// a subdirectory and are read as data.
func (m Muse) Review(ctx context.Context, req Request) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "reviewd-engine-")
	if err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}
	defer os.RemoveAll(tmp)
	promptFile, schemaFile := filepath.Join(tmp, "prompt.md"), filepath.Join(tmp, "report.schema.json")
	if err := os.WriteFile(promptFile, []byte(req.Prompt), 0o600); err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}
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
	args := []string{"exec", "--provider", "meta"}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	args = append(args,
		"--reasoning-effort", effort,
		"--workspace", req.Workspace,
		"--disable-write", "--disable-approval", "--user-input-auto-resolve",
		// The default sandbox network is an open proxy. Anything the model's
		// shell can read, it could send out.
		"--sandbox-network", "restricted",
		"--no-foreign-personal-context", "--parallel-tool-calls", "--no-session-log",
		"--output-schema", schemaFile,
		"--prompt-file", promptFile)
	if req.TrustWorkspace {
		args = append(args, "--trust-workspace")
	}

	bin := m.Bin
	if bin == "" {
		bin = "muse"
	}
	return runSubprocess(ctx, runSpec{
		name:        "muse",
		bin:         bin,
		args:        args,
		dir:         req.Workspace,
		envPrefixes: []string{"MUSE_", "META_"},
		extraEnv:    limitEnv(req),
	})
}
