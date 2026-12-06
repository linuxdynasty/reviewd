package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOnlyOpenCodeImplementsRepairer(t *testing.T) {
	if _, ok := any(OpenCode{}).(Repairer); !ok {
		t.Fatal("OpenCode does not implement Repairer")
	}
	for name, eng := range map[string]Engine{
		"muse":   Muse{},
		"codex":  Codex{},
		"claude": Claude{},
		"cursor": Cursor{},
		"pi":     Pi{},
		"echo":   Echo{},
	} {
		if _, ok := any(eng).(Repairer); ok {
			t.Errorf("%s unexpectedly implements Repairer; only opencode currently implements Repairer", name)
		}
	}
}

func TestOpenCodeRepairAlwaysDeniesBashAndWritesAndEnforcesAllowlist(t *testing.T) {
	t.Setenv("GH_TOKEN", "secret-gh-token")
	t.Setenv("OPENAI_API_KEY", "sk-openai-other")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-secret")
	t.Setenv("CURSOR_API_KEY", "cur-secret")
	ws := t.TempDir()

	const report = `{"verdict":"repaired","proof_tier":"unit","summary":[],"proof":[{"requirement":"focused-tests","status":"missing","evidence":"not run"}],"not_checked":[],"findings":[]}`
	fenced := "```json\n" + report + "\n```"
	ev, err := json.Marshal(map[string]any{
		"type": "text",
		"part": map[string]any{"type": "text", "text": fenced},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := `cat > "$(dirname "$0")/stdin"
printf '%s\n' '{"type":"text","part":{"type":"text","text":"thinking..."}}'
printf '%s\n' '{"type":"tool_use","part":{"type":"tool","output":"read file"}}'
printf '%s\n' '` + string(ev) + `'`
	bin, logFile := fakeCLI(t, "opencode", body)

	out, err := (OpenCode{Bin: bin}).Repair(context.Background(), RepairRequest{
		Workspace: ws,
		Model:     "anthropic/claude-sonnet",
		ProofIDs:  []string{"focused-tests", "race"},
		Prompt:    "repair-json-prompt",
	})
	if err != nil {
		t.Fatalf("OpenCode.Repair() error = %v", err)
	}
	if string(out) != report {
		t.Fatalf("OpenCode.Repair() = %q, want %q", out, report)
	}

	logBytes, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	gotLog := string(logBytes)
	if strings.Contains(strings.Split(gotLog, "\n")[0], "repair-json-prompt") {
		t.Errorf("opencode repair must pass prompt on stdin, not argv:\n%s", gotLog)
	}
	for _, want := range []string{
		"run --standalone --format json -m anthropic/claude-sonnet",
		"GH_TOKEN=\n",
		"ANTHROPIC_API_KEY=sk-ant-secret\n",
		"OPENAI_API_KEY=\n",
		"CURSOR_API_KEY=\n",
		`"bash":"deny"`,
		`"edit":"deny"`,
		`"write":"deny"`,
		`"patch":"deny"`,
		`"webfetch":"deny"`,
		`"websearch":"deny"`,
	} {
		if !strings.Contains(gotLog, want) {
			t.Errorf("opencode repair log missing %q:\n%s", want, gotLog)
		}
	}

	stdinBytes, err := os.ReadFile(filepath.Join(filepath.Dir(logFile), "stdin"))
	if err != nil {
		t.Fatal(err)
	}
	gotStdin := string(stdinBytes)
	if !strings.HasPrefix(gotStdin, "repair-json-prompt") {
		t.Errorf("stdin does not start with repair prompt: %.120q", gotStdin)
	}
	for _, want := range []string{"# Report schema", `"focused-tests"`, `"race"`} {
		if !strings.Contains(gotStdin, want) {
			t.Errorf("stdin missing %q:\n%.400q", want, gotStdin)
		}
	}
}

func TestOpenCodeRepairFiltersToolOutputAndCapsOversizeOutput(t *testing.T) {
	t.Run("tool output filtered", func(t *testing.T) {
		body := "cat >/dev/null\n" +
			bigLines(`{"type":"tool_use","part":{"type":"tool","output":"`, `"}}`, "30") +
			"\nprintf '%s\\n' '" + textEvent + "'"
		bin, _ := fakeCLI(t, "opencode", body)
		out, err := (OpenCode{Bin: bin}).Repair(context.Background(), RepairRequest{Workspace: t.TempDir(), Prompt: "p"})
		if err != nil || string(out) != `{"verdict":"ok"}` {
			t.Fatalf("Repair() = %.200q, %v; want report, nil", out, err)
		}
	})

	t.Run("oversize output stopped", func(t *testing.T) {
		body := "cat >/dev/null\ntrap '' PIPE\n{ " + bigLines(`{"type":"text","part":{"type":"text","text":"`, `"}}`, "30") + "; } 2>/dev/null\nsleep 60"
		bin, _ := fakeCLI(t, "opencode", body)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		start := time.Now()
		_, err := (OpenCode{Bin: bin}).Repair(ctx, RepairRequest{Workspace: t.TempDir(), Prompt: "p"})
		if err == nil || !strings.Contains(err.Error(), "wrote more than") {
			t.Fatalf("Repair() error = %v; want output limit error", err)
		}
		if d := time.Since(start); d > 15*time.Second {
			t.Errorf("Repair() took %v; process must be killed at the limit", d)
		}
	})

	t.Run("transient rate limit classified", func(t *testing.T) {
		bin, _ := fakeCLI(t, "opencode", "cat >/dev/null\necho 'HTTP 429 rate limit exceeded' >&2\nexit 1")
		_, err := (OpenCode{Bin: bin}).Repair(context.Background(), RepairRequest{Workspace: t.TempDir(), Prompt: "p"})
		var te *TransientError
		if !errors.As(err, &te) {
			t.Fatalf("Repair() error = %v, want *TransientError", err)
		}
	})
}
