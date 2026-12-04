package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/ledger"
)

// useFindingEngine points the app at a fake muse that reports one finding on
// the fixture's added line, with the given contract.
func useFindingEngine(t *testing.T, e *env, contract string) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "muse")
	script := `#!/bin/sh
echo '{"verdict":"fake","proof_tier":"unit","summary":[],"proof":[{"requirement":"focused-tests","status":"satisfied","evidence":"go test ./... passed"}],"not_checked":[],"findings":[{"severity":"P1","confidence":"high","class":"leak","title":"t","file":"a.go","line":2,"quote":"var added = 2","contract":"` + contract + `","verification":"read","fix":"f"}]}'
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e.opts.LookPath = func(string) (string, error) { return bin, nil }
}

func onceWithMuse(t *testing.T, e *env) (reviewed, failed int) {
	t.Helper()
	cfg := testConfig(t, e.state, "")
	cfg.Defaults.Engine = "muse"
	cfg.Targets[0].Engine = ""
	a, err := New(context.Background(), cfg, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	st, err := a.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return st.Reviewed, st.Failed
}

// storedContracts returns the contract of every stored finding. The tests here
// give each finding of a class and directory the same group, so a group's count
// beyond its distinct contracts shows up as a repeat.
func storedContracts(t *testing.T, state string) []string {
	t.Helper()
	led, err := ledger.Open(filepath.Join(state, "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()
	groups, err := led.Recurrences(context.Background(), ledger.RecurrenceQuery{Min: 1})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, g := range groups {
		out = append(out, fmt.Sprintf("%d x %s", g.Count, strings.Join(g.Contracts, "+")))
	}
	return out
}

func TestAReviewsFindingsReachTheLedgerAndARereviewLeavesThem(t *testing.T) {
	e := newEnv(t)
	useFindingEngine(t, e, "first")
	if reviewed, _ := onceWithMuse(t, e); reviewed != 1 {
		t.Fatalf("reviewed = %d, want 1", reviewed)
	}
	if got := storedContracts(t, e.state); len(got) != 1 || got[0] != "1 x first" {
		t.Fatalf("findings after the first review = %v, want [1 x first]", got)
	}

	useFindingEngine(t, e, "second")
	e.opts.Rereview = true
	if reviewed, _ := onceWithMuse(t, e); reviewed != 1 {
		t.Fatalf("re-reviewed = %d, want 1", reviewed)
	}
	if got := storedContracts(t, e.state); len(got) != 1 || got[0] != "1 x first" {
		t.Errorf("findings after the re-review = %v, want the first record only", got)
	}
}

func TestAReviewThatCannotBePostedStoresNoFindingsAndTheRetryDoes(t *testing.T) {
	e := newEnv(t)
	useFindingEngine(t, e, "first")
	e.gh.failPost = true
	if reviewed, failed := onceWithMuse(t, e); reviewed != 0 || failed != 1 {
		t.Fatalf("reviewed = %d, failed = %d; want the post to fail", reviewed, failed)
	}
	if got := storedContracts(t, e.state); len(got) != 0 {
		t.Errorf("findings = %v, want none for a failed review", got)
	}
	if got := ledgerTotal(t, e.state); got != 0 {
		t.Errorf("reviews = %d, want none for a failed review", got)
	}

	e.gh.failPost = false
	if reviewed, _ := onceWithMuse(t, e); reviewed != 1 {
		t.Fatal("the retry did not review")
	}
	if got := storedContracts(t, e.state); len(got) != 1 || got[0] != "1 x first" {
		t.Errorf("findings after the retry = %v, want one", got)
	}
}
