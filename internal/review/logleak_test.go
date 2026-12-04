package review

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

const logToken = "ghp_Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6"

// leakySetup is setup with a captured log and a secret to protect.
func leakySetup(t *testing.T, eng *recordingEngine) (*Reviewer, *fakeWorkspaces, *bytes.Buffer) {
	t.Helper()
	r, _, ws := setup(t, eng)
	var buf bytes.Buffer
	r.Log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r.Secrets = []string{logToken}
	return r, ws, &buf
}

func assertNoToken(t *testing.T, what, text string) {
	t.Helper()
	for name, needle := range map[string]string{
		"raw":    logToken,
		"base64": base64.StdEncoding.EncodeToString([]byte(logToken)),
	} {
		if strings.Contains(text, needle) {
			t.Errorf("%s contains the token (%s form):\n%s", what, name, text)
		}
	}
}

func TestACredentialInAChangedPathNeverReachesTheLog(t *testing.T) {
	// The sandboxed shell can read the token file and create a file named after
	// it; the changed-path warning would then print the token.
	r, ws, buf := leakySetup(t, &recordingEngine{out: report("")})
	ws.modified = []string{"notes/" + logToken + ".txt", "gen/other.go"}
	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	assertNoToken(t, "the log", buf.String())
	if !strings.Contains(buf.String(), "gen/other.go") {
		t.Errorf("a clean changed path was dropped from the warning too:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "changed=2") {
		t.Errorf("the warning lost the count of changed paths:\n%s", buf.String())
	}
}

func TestACredentialInAnEngineErrorDoesNotLeaveReview(t *testing.T) {
	// The engine's stderr tail is part of its error, and the error is logged and
	// recorded by the caller.
	r, _, _ := leakySetup(t, &recordingEngine{err: errors.New("engine: muse: exit status 1: cat: " + logToken)})
	_, err := r.Review(context.Background(), job)
	if err == nil {
		t.Fatal("Review() succeeded though the engine failed")
	}
	assertNoToken(t, "the returned error", err.Error())
	if !strings.Contains(err.Error(), "engine") {
		t.Errorf("the error lost its cause: %v", err)
	}
}

func TestACredentialInARejectedFindingIsNotLogged(t *testing.T) {
	// PostGuarded refuses a report whose rejected findings carry a credential and
	// returns before the rejected-finding log lines, so the log stays clean.
	rejected := `{"severity":"P1","confidence":"high","class":"false-green-proof","title":"Leaks ` + logToken + `",
 "file":"missing.go","line":9,"quote":"nothing","contract":"c","verification":"v","fix":"f"}`
	r, _, buf := leakySetup(t, &recordingEngine{out: report(rejected)})
	_, _ = r.Review(context.Background(), job) // the guard may refuse to post; the log must be clean either way
	assertNoToken(t, "the log", buf.String())
}

func TestACredentialSplitAcrossTwoChangedPathsIsNotLogged(t *testing.T) {
	// Two names printed side by side read as one string.
	r, ws, buf := leakySetup(t, &recordingEngine{out: report("")})
	ws.modified = []string{"-/" + logToken[:20], "-/" + logToken[20:]}
	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	if strings.Contains(buf.String(), logToken[:20]) && strings.Contains(buf.String(), logToken[20:]) {
		t.Errorf("both halves of the token are in the log:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "changed=2") {
		t.Errorf("the warning lost the count of changed paths:\n%s", buf.String())
	}
}

func TestSecretsForRepoBlocksPostingAndLogsForDynamicToken(t *testing.T) {
	const dynTok = "ghs_DynamicReviewToken88QmN4vT7bKd02Lw"
	r, gh, _ := setup(t, &recordingEngine{
		out: []byte(`{"verdict":"token is ` + dynTok + `","proof_tier":"unit","summary":[],"proof":[` + satisfiedFocusedTestsProof + `],"not_checked":[],"findings":[]}`),
	})
	var buf bytes.Buffer
	r.Log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r.SecretsForRepo = func(_ context.Context, repo string) []string {
		if repo != job.Repo {
			t.Errorf("SecretsForRepo repo = %q, want %q", repo, job.Repo)
		}
		return []string{dynTok}
	}

	if _, err := r.Review(context.Background(), job); err == nil {
		t.Fatal("Review() posted output containing dynamic installation token")
	}
	if len(gh.reviews) != 0 {
		t.Errorf("posted %d reviews despite dynamic token leak", len(gh.reviews))
	}
	if strings.Contains(buf.String(), "DynamicReviewToken") {
		t.Errorf("log leaked dynamic token:\n%s", buf.String())
	}
}
