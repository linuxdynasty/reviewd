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
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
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
	// Effort is the reasoning effort; empty means "high".
	Effort string
	// TrustWorkspace lets the engine load the rules and skills found at the
	// workspace root. Set it only when everything at that root came from the
	// base branch; never for a root the pull request could have written to.
	TrustWorkspace bool
}

// Engine produces a JSON report for a request.
type Engine interface {
	Review(ctx context.Context, req Request) ([]byte, error)
}

// Names lists the supported engine names.
func Names() []string { return []string{"muse", "echo"} }

// New returns the engine called name. bin is the path to its executable and
// may be empty to search PATH.
func New(name, bin string) (Engine, error) {
	switch name {
	case "muse":
		return Muse{Bin: bin}, nil
	case "echo":
		return Echo{Report: []byte(`{"verdict":"echo engine: no review was performed","proof_tier":"none","summary":[],"not_checked":["everything"],"findings":[],"proof":[]}`)}, nil
	}
	return nil, fmt.Errorf("engine: unsupported engine %q (supported: %s)", name, strings.Join(Names(), ", "))
}

// Echo returns a fixed report without running anything. It exercises the rest
// of the pipeline in tests and dry runs.
type Echo struct{ Report []byte }

// Review returns the canned report.
func (e Echo) Review(context.Context, Request) ([]byte, error) { return e.Report, nil }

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
	if err := os.WriteFile(schemaFile, reportSchema, 0o600); err != nil {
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
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = engineEnv()
	cmd.Dir = req.Workspace
	// Run in its own process group and kill the whole group on cancel, so a
	// shell the model started cannot outlive a timed-out review. This reaches
	// processes in that group only: one that calls setsid starts its own group
	// and survives (a known limit, see the README).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var stdout limitedBuffer
	stdout.limit = MaxOutputBytes
	var stderr tailBuffer
	stderr.keep = stderrTail
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err = cmd.Run()
	// Kill what is still in the engine's process group, however the run ended.
	// The group is already gone after a normal exit; this is a no-op then.
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("engine: muse stopped: %w", ctx.Err())
		}
		if stdout.overflow {
			return nil, fmt.Errorf("engine: muse wrote more than %d bytes", MaxOutputBytes)
		}
		msg := fmt.Sprintf("engine: muse: %v: %s", err, strings.TrimSpace(stderr.String()))
		if after, ok := classifyTransient(stderr.String(), time.Now()); ok {
			return nil, &TransientError{RetryAfter: after, Msg: msg}
		}
		return nil, errors.New(msg)
	}
	return []byte(strings.TrimSpace(stdout.String())), nil
}

// engineEnv passes the engine only what it needs to run and log in. The
// GitHub token and every other credential in reviewd's environment stay out:
// the model's shell sees this environment, and its input is untrusted.
func engineEnv() []string {
	exact := map[string]bool{
		"PATH": true, "HOME": true, "TMPDIR": true, "LANG": true, "LC_ALL": true,
		"USER": true, "LOGNAME": true, "TERM": true, "SHELL": true,
		"XDG_CONFIG_HOME": true, "XDG_DATA_HOME": true, "XDG_STATE_HOME": true, "XDG_CACHE_HOME": true,
	}
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if exact[name] || strings.HasPrefix(name, "MUSE_") || strings.HasPrefix(name, "META_") {
			env = append(env, kv)
		}
	}
	return env
}
