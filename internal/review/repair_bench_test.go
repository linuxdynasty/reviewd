package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
)

func TestSingleTurnRepairNeverLeaksCredentials(t *testing.T) {
	t.Run("parse error raw secret skips repair", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: append(report(""), (" trailing " + logToken)...)},
			repairOut:       report(""),
		}
		r, _, _, buf := repairSetup(t, eng)
		r.Secrets = []string{logToken}

		_, err := r.Review(context.Background(), job)
		if err == nil {
			t.Fatal("Review() succeeded on leaking unparsable output")
		}
		if eng.repairCalls != 0 {
			t.Errorf("Repair calls = %d, want 0 when raw output leaks credential", eng.repairCalls)
		}
		assertNoToken(t, "the log", buf.String())
		assertNoToken(t, "the returned error", err.Error())
	})

	t.Run("parse error unknown key secret skips repair", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: []byte(`{"` + logToken + `":1}`)},
			repairOut:       report(""),
		}
		r, _, _, buf := repairSetup(t, eng)
		r.Secrets = []string{logToken}

		_, err := r.Review(context.Background(), job)
		if err == nil {
			t.Fatal("Review() succeeded on leaking unknown key")
		}
		if eng.repairCalls != 0 {
			t.Errorf("Repair calls = %d, want 0 when parse error leaks credential", eng.repairCalls)
		}
		assertNoToken(t, "the log", buf.String())
		assertNoToken(t, "the returned error", err.Error())
	})

	t.Run("omitted proof raw secret skips repair", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{
				out: []byte(`{"verdict":"token ` + logToken + `","proof_tier":"unit","summary":[],"proof":[],"not_checked":[],"findings":[]}`),
			},
			repairOut: report(""),
		}
		r, _, _, buf := repairSetup(t, eng)
		r.Secrets = []string{logToken}

		_, err := r.Review(context.Background(), job)
		if err == nil {
			t.Fatal("Review() succeeded on omitted proof with secret")
		}
		if eng.repairCalls != 0 {
			t.Errorf("Repair calls = %d, want 0 when raw output leaks credential", eng.repairCalls)
		}
		assertNoToken(t, "the log", buf.String())
		assertNoToken(t, "the returned error", err.Error())
	})

	t.Run("dynamic repo secret skips repair", func(t *testing.T) {
		const dynTok = "ghs_DynamicRepairToken88QmN4vT7bKd02Lw"
		eng := &repairingEngine{
			recordingEngine: recordingEngine{
				out: []byte(`{"verdict":"token ` + dynTok + `","proof_tier":"unit","summary":[],"proof":[],"not_checked":[],"findings":[]}`),
			},
			repairOut: report(""),
		}
		r, _, _, buf := repairSetup(t, eng)
		r.SecretsForRepo = func(context.Context, string) []string { return []string{dynTok} }

		if _, err := r.Review(context.Background(), job); err == nil {
			t.Fatal("Review() succeeded on omitted proof with dynamic secret")
		}
		if eng.repairCalls != 0 {
			t.Errorf("Repair calls = %d, want 0 when dynamic secret is in raw output", eng.repairCalls)
		}
		if strings.Contains(buf.String(), "DynamicRepairToken") {
			t.Errorf("log leaked dynamic token:\n%s", buf.String())
		}
	})

	t.Run("repair error containing secret is scrubbed", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: reportWithProof("")},
			repairErr:       errors.New("engine: opencode: stderr had " + logToken),
		}
		r, _, _, buf := repairSetup(t, eng)
		r.Secrets = []string{logToken}

		_, err := r.Review(context.Background(), job)
		if err == nil {
			t.Fatal("Review() succeeded despite repair failure")
		}
		assertNoToken(t, "the log", buf.String())
		assertNoToken(t, "the returned error", err.Error())
	})

	t.Run("repaired unparsable output containing secret is scrubbed", func(t *testing.T) {
		eng := &repairingEngine{
			recordingEngine: recordingEngine{out: reportWithProof("")},
			repairOut:       []byte(`not json ` + logToken),
		}
		r, _, _, buf := repairSetup(t, eng)
		r.Secrets = []string{logToken}

		_, err := r.Review(context.Background(), job)
		if err == nil {
			t.Fatal("Review() succeeded despite unparsable repaired output")
		}
		assertNoToken(t, "the log", buf.String())
		assertNoToken(t, "the returned error", err.Error())
	})
}

func TestSingleTurnRepairTruncatesOversizedPriorOutputOnUTF8Boundary(t *testing.T) {
	// Place a 3-byte UTF-8 rune ("€") straddling maxRepairInputBytes.
	prefix := strings.Repeat("a", maxRepairInputBytes-1)
	raw := []byte(prefix + "€" + strings.Repeat("b", 1000))

	eng := &repairingEngine{
		recordingEngine: recordingEngine{out: raw},
		repairOut:       report(""),
	}
	r, _, _, _ := repairSetup(t, eng)

	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	if eng.repairCalls != 1 {
		t.Fatalf("Repair calls = %d, want 1", eng.repairCalls)
	}
	prompt := eng.repairReqs[0].Prompt
	if !utf8.ValidString(prompt) {
		t.Fatal("repair prompt contains invalid UTF-8 after truncation")
	}
	if !strings.Contains(prompt, "... (cut)") {
		t.Errorf("repair prompt was not truncated:\nlen=%d", len(prompt))
	}
	if len(prompt) > maxRepairInputBytes+4096 {
		t.Errorf("repair prompt length = %d, want bounded near %d", len(prompt), maxRepairInputBytes)
	}
}

func TestSingleTurnRepairRevalidatesFindingsAgainstCheckout(t *testing.T) {
	fabricated := `{"severity":"P1","confidence":"high","class":"false-green-proof","title":"Fabricated",` +
		`"file":"a.go","line":2,"quote":"does not exist in checkout","contract":"c","verification":"v","fix":"f"}`
	eng := &repairingEngine{
		recordingEngine: recordingEngine{out: reportWithProof("")},
		repairOut:       report(fabricated),
	}
	r, gh, _, _ := repairSetup(t, eng)

	res, err := r.Review(context.Background(), job)
	if err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	if res.RejectedBlocking != 1 || res.P1 != 0 || !res.Blocking {
		t.Errorf("result = %+v, want RejectedBlocking=1 P1=0 Blocking=true (repaired finding must be validated)", res)
	}
	if len(gh.reviews) != 1 || len(gh.reviews[0].Comments) != 0 {
		t.Errorf("posted %d reviews with %d inline comments, want 1 review with 0 inline comments", len(gh.reviews), len(gh.reviews[0].Comments))
	}
}

func TestSingleTurnRepairEndToEndWithFakeOpenCodeTiming(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "opencode")
	countFile := filepath.Join(dir, "calls.log")
	omittedEv, err := json.Marshal(map[string]any{
		"type": "text",
		"part": map[string]any{"type": "text", "text": string(reportWithProof(""))},
	})
	if err != nil {
		t.Fatal(err)
	}
	repairedEv, err := json.Marshal(map[string]any{
		"type": "text",
		"part": map[string]any{"type": "text", "text": string(report(""))},
	})
	if err != nil {
		t.Fatal(err)
	}
	// When OPENCODE_CONFIG denies bash (repair pass), respond quickly with repaired JSON.
	// When OPENCODE_CONFIG allows bash (full review with RunChecks=true), sleep 200ms and omit proof.
	script := `#!/bin/sh
cat >/dev/null
cfg="$(cat "$OPENCODE_CONFIG")"
case "$cfg" in
  *'"bash":"deny"'*)
    echo "repair" >> "` + countFile + `"
    sleep 0.02
    printf '%s\n' '` + string(repairedEv) + `'
    ;;
  *)
    echo "review" >> "` + countFile + `"
    sleep 0.2
    printf '%s\n' '` + string(omittedEv) + `'
    ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	r, gh, _ := setup(t, &recordingEngine{})
	r.RunChecks = true
	r.Engines = func(string) (engine.Engine, error) { return engine.OpenCode{Bin: bin}, nil }
	r.Log = slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	ocJob := job
	ocJob.Engine = "opencode"

	start := time.Now()
	res, err := r.Review(context.Background(), ocJob)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("OpenCode end-to-end Review() error = %v", err)
	}
	if res.Blocking || res.MissingProof != 0 || len(gh.reviews) != 1 {
		t.Fatalf("result = %+v, reviews=%d; want clean posted review", res, len(gh.reviews))
	}
	callsBytes, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(callsBytes)); got != "review\nrepair" {
		t.Errorf("opencode invocations = %q, want \"review\\nrepair\"", got)
	}
	t.Logf("single-turn repair end-to-end recovered in %v (1 review + 1 bash-denied repair)", elapsed)
}

func BenchmarkSingleTurnRepairVsFullRetry(b *testing.B) {
	const (
		reviewLatency = 50 * time.Millisecond
		repairLatency = 5 * time.Millisecond
	)

	b.Run("full_retry_non_repairer", func(b *testing.B) {
		for range b.N {
			eng := &recordingEngine{out: reportWithProof(""), sleep: reviewLatency}
			r, _, _ := setupBench(b, eng)
			if _, err := r.Review(context.Background(), job); err == nil {
				b.Fatal("first attempt unexpectedly succeeded")
			}
			eng.out = report("")
			if _, err := r.Review(context.Background(), job); err != nil {
				b.Fatalf("retry attempt failed: %v", err)
			}
		}
	})

	b.Run("single_turn_repair", func(b *testing.B) {
		for range b.N {
			eng := &repairingEngine{
				recordingEngine: recordingEngine{out: reportWithProof(""), sleep: reviewLatency},
				repairOut:       report(""),
				repairSleep:     repairLatency,
			}
			r, _, _ := setupBench(b, eng)
			if _, err := r.Review(context.Background(), job); err != nil {
				b.Fatalf("repaired attempt failed: %v", err)
			}
		}
	})
}

func setupBench(b *testing.B, eng engine.Engine) (*Reviewer, *fakeGitHub, *fakeWorkspaces) {
	b.Helper()
	gh := &fakeGitHub{diff: sampleDiff, files: []github.File{{Filename: "a.go"}}, headSHA: head}
	ws := &fakeWorkspaces{t: nil, base: map[string]string{"AGENTS.md": "Maintainer rule: use rg.\n"}}
	wsDir := b.TempDir()
	if err := os.MkdirAll(filepath.Join(wsDir, "repo"), 0o755); err != nil {
		b.Fatal(err)
	}
	r := &Reviewer{
		GitHub:     gh,
		Workspaces: benchWorkspaces{dir: wsDir, base: ws.base},
		Self:       "reviewd-bot",
		Engines:    func(string) (engine.Engine, error) { return eng, nil },
		Timeout:    time.Minute,
		Log:        slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	}
	return r, gh, ws
}

type benchWorkspaces struct {
	dir  string
	base map[string]string
}

func (w benchWorkspaces) Checkout(context.Context, string, int, string) (Checkout, error) {
	var closed int
	var baseAsked string
	var extracted extractCall
	var goCacheCalls []goCacheCall
	return &fakeCheckout{
		dir: w.dir, closed: &closed, base: w.base, baseAsked: &baseAsked,
		extracted: &extracted, goCacheCalls: &goCacheCalls,
		files: map[string][]string{"a.go": {"package a", "var added = 2", "var also = 3"}},
	}, nil
}
