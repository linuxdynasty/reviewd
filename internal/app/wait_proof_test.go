package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"testing"
)

func TestAppWiresProofScopedCheckWaitingEndToEnd(t *testing.T) {
	e := newEnv(t)
	e.gh.filesJSON = `[{"filename":"docs/guide.md","status":"modified","additions":1,"deletions":0,"patch":"@@ -1 +1,2 @@\n # doc\n+more"}]`
	e.gh.diffText = "diff --git a/docs/guide.md b/docs/guide.md\n--- a/docs/guide.md\n+++ b/docs/guide.md\n@@ -1 +1,2 @@\n # doc\n+more\n"
	e.gh.checkRunsJSON = `{"total_count":1,"check_runs":[{"name":"deploy-preview","status":"in_progress"}]}`

	// First: base .reviewd.toml adds a rule requiring docs-check -> does not match deploy-preview,
	// so docs PR dispatches immediately without waiting.
	repoToml := "[[proof_rules]]\nid = \"docs-lint\"\ntier = \"unit\"\nwhy = \"Docs lint ran.\"\npaths = [\"docs/**\"]\ncheck_patterns = [\"docs-lint\"]\n"
	e.gh.contentsJSON = map[string]string{
		".reviewd.toml": fmt.Sprintf(`{"type":"file","encoding":"base64","size":%d,"content":%q}`, len(repoToml), base64.StdEncoding.EncodeToString([]byte(repoToml))),
	}

	cfg := testConfig(t, e.state, "wait_for_checks = true\nwait_for_checks_scope = \"proof\"\n")
	a, err := New(context.Background(), cfg, e.opts)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer a.Close()

	// When pending check matches .reviewd.toml rule, app waits instead of reviewing.
	e.gh.checkRunsJSON = `{"total_count":1,"check_runs":[{"name":"docs-lint","status":"in_progress"}]}`
	st, err := a.Once(context.Background())
	if err != nil {
		t.Fatalf("Once() error = %v", err)
	}
	if st.WaitingForChecks != 1 || st.Reviewed != 0 {
		t.Fatalf("matching .reviewd.toml check stats = %+v, want WaitingForChecks=1 Reviewed=0", st)
	}

	// When only unrelated check is pending, app dispatches immediately.
	e.gh.checkRunsJSON = `{"total_count":1,"check_runs":[{"name":"deploy-preview","status":"in_progress"}]}`
	st, err = a.Once(context.Background())
	if err != nil {
		t.Fatalf("Once() error = %v", err)
	}
	if st.WaitingForChecks != 0 || st.Reviewed != 1 {
		t.Fatalf("unrelated check stats = %+v, want WaitingForChecks=0 Reviewed=1", st)
	}
}
