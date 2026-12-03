package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const textEvent = `{"type":"text","part":{"type":"text","text":"{\"verdict\":\"ok\"}"}}`

// bigLines prints n copies of a line that starts with prefix and is padded to
// about 100 KiB.
func bigLines(prefix, suffix string, n string) string {
	return "pad=$(head -c 100000 /dev/zero | tr '\\0' x); i=0; while [ $i -lt " + n +
		" ]; do printf '%s%s%s\\n' '" + prefix + "' \"$pad\" '" + suffix + "'; i=$((i+1)); done"
}

func TestOpenCodeToolOutputDoesNotCountAgainstLimit(t *testing.T) {
	body := "cat >/dev/null\n" +
		bigLines(`{"type":"tool_use","part":{"type":"tool","output":"`, `"}}`, "30") +
		"\nprintf '%s\\n' '" + textEvent + "'"
	bin, _ := fakeCLI(t, "opencode", body)
	out, err := OpenCode{Bin: bin}.Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"})
	if err != nil || string(out) != `{"verdict":"ok"}` {
		t.Fatalf("Review() = %.200q, %v; want the report, nil", out, err)
	}
}

func TestOpenCodeOversizeOutputFailsAndStopsTheProcess(t *testing.T) {
	cases := map[string]string{
		"report text":      bigLines(`{"type":"text","part":{"type":"text","text":"`, `"}}`, "30"),
		"plain output":     bigLines("", "", "30"),
		"one endless line": "head -c 20000000 /dev/zero | tr '\\0' x",
	}
	for name, emit := range cases {
		t.Run(name, func(t *testing.T) {
			// The sleep stands in for an engine that keeps working after
			// reviewd has stopped reading.
			bin, _ := fakeCLI(t, "opencode", "cat >/dev/null\ntrap '' PIPE\n{ "+emit+"; } 2>/dev/null\nsleep 60")
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			start := time.Now()
			_, err := OpenCode{Bin: bin}.Review(ctx, Request{Workspace: t.TempDir(), Prompt: "p"})
			if err == nil || !strings.Contains(err.Error(), "wrote more than") {
				t.Fatalf("Review() error = %v; want an output limit error", err)
			}
			if d := time.Since(start); d > 15*time.Second {
				t.Errorf("Review() took %v; the process must be killed at the limit", d)
			}
		})
	}
}

func TestOpenCodeReportIsTheFinalTextEvent(t *testing.T) {
	body := "cat >/dev/null\nprintf '%s\\n' " +
		`'{"type":"text","part":{"type":"text","text":"I will start by reading the packet."}}' ` +
		`'{"type":"tool_use","part":{"type":"tool"}}' ` +
		"'" + textEvent + "'"
	bin, _ := fakeCLI(t, "opencode", body)
	out, err := OpenCode{Bin: bin}.Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"})
	if err != nil || string(out) != `{"verdict":"ok"}` {
		t.Fatalf("Review() = %q, %v; want only the final text, nil", out, err)
	}
}

func TestOpenCodeFencedReportIsUnwrapped(t *testing.T) {
	const event = `{"type":"text","part":{"type":"text","text":"` + "```json" + `\n{\"verdict\":\"ok\"}\n` + "```" + `"}}`
	bin, _ := fakeCLI(t, "opencode", "cat >/dev/null\nprintf '%s\\n' '"+event+"'")
	out, err := OpenCode{Bin: bin}.Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"})
	if err != nil || string(out) != `{"verdict":"ok"}` {
		t.Fatalf("Review() = %q, %v; want the report without its fence, nil", out, err)
	}
}

func TestOpenCodeFinalLineWithoutNewline(t *testing.T) {
	review := func(t *testing.T, emit string) ([]byte, error) {
		t.Helper()
		bin, _ := fakeCLI(t, "opencode", "cat >/dev/null\n"+emit)
		return OpenCode{Bin: bin}.Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p"})
	}
	t.Run("kept", func(t *testing.T) {
		out, err := review(t, "printf '%s' '"+textEvent+"'")
		if err != nil || string(out) != `{"verdict":"ok"}` {
			t.Fatalf("Review() = %q, %v; want the report, nil", out, err)
		}
	})
	t.Run("over the limit", func(t *testing.T) {
		// Past the kept limit but under the line limit, so only the final
		// flush can refuse it.
		out, err := review(t, "head -c 1500000 /dev/zero | tr '\\0' x")
		if err == nil || !strings.Contains(err.Error(), "wrote more than") {
			t.Fatalf("Review() = %.50q, %v; want an output limit error", out, err)
		}
	})
}

func TestUnfence(t *testing.T) {
	const rep = `{"verdict":"ok"}`
	prose := "Here is the report:\n```json\n" + rep + "\n```"
	two := "```json\n{}\n```\nand\n```json\n{}\n```"
	cases := map[string]struct{ in, want string }{
		"json fence":       {"```json\n" + rep + "\n```", rep},
		"upper-case tag":   {"```JSON\n" + rep + "\n```", rep},
		"spaced tag":       {"``` json \n" + rep + "\n```", rep},
		"other language":   {"```go\nx\n```", "```go\nx\n```"},
		"bare fence":       {"```\n" + rep + "\n```", rep},
		"no fence":         {rep, rep},
		"prose then fence": {prose, prose},
		"two fences":       {two, two},
		"unclosed":         {"```json\n" + rep, "```json\n" + rep},
		"fence in string":  {"```json\n{\"v\":\"a ``` b\"}\n```", "{\"v\":\"a ``` b\"}"},
	}
	for name, c := range cases {
		if got := unfence(c.in); got != c.want {
			t.Errorf("%s: unfence(%q) = %q; want %q", name, c.in, got, c.want)
		}
	}
}

func TestOpenCodePromptCarriesReportSchema(t *testing.T) {
	bin, logFile := fakeCLI(t, "opencode", "cat > \"$(dirname \"$0\")/stdin\"\nprintf '%s\\n' '"+textEvent+"'")
	if _, err := (OpenCode{Bin: bin}).Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "review-this"}); err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	got, err := os.ReadFile(filepath.Join(filepath.Dir(logFile), "stdin"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(got), "review-this") || !strings.Contains(string(got), string(reportSchema)) {
		t.Errorf("stdin = %.300q; want the prompt followed by the report schema", got)
	}
}
