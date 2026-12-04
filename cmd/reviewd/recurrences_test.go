package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/ledger"
)

func recurrences(t *testing.T, home string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	// No token and no API: the report only reads the local ledger.
	code = run(context.Background(), append([]string{"recurrences"}, args...), environment{
		stdout: &out, stderr: &errb, home: home, getenv: func(string) string { return "" },
	})
	return code, out.String(), errb.String()
}

// seedLedger writes one finding per pull request of o/r in goodConfig's state
// directory, each reviewed age ago.
func seedLedger(t *testing.T, home string, age time.Duration, contracts ...string) {
	t.Helper()
	state := filepath.Join(home, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	led, err := ledger.Open(filepath.Join(state, "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()
	for i, c := range contracts {
		err := led.Record(context.Background(), ledger.Entry{
			Repo: "o/r", PR: i + 1, HeadSHA: c, ReviewID: "1", Engine: "muse", ReviewedAt: time.Now().Add(-age),
			Findings: []ledger.Finding{{Severity: "P1", Confidence: "high", Class: "leak", Dir: "internal/x", Contract: c, Title: "t"}},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestRecurrencesPrintsGroupsWithSampleContracts(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	seedLedger(t, home, time.Hour, "close the\nbody", "close rows")

	code, out, errs := recurrences(t, home)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, errs)
	}
	for _, want := range []string{"o/r", "leak", "internal/x", "2 findings in 2 pull requests", "- close the body\n", "- close rows\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestRecurrencesJSONIsAnArrayOfGroups(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	seedLedger(t, home, time.Hour, "a", "b")

	code, out, errs := recurrences(t, home, "--json", "--repo", "O/R")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, errs)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if len(got) != 1 {
		t.Fatalf("groups = %v, want one", got)
	}
	g := got[0]
	if g["repo"] != "o/r" || g["class"] != "leak" || g["dir"] != "internal/x" || g["count"] != float64(2) || g["prs"] != float64(2) {
		t.Errorf("group = %v", g)
	}
	if c, ok := g["sample_contracts"].([]any); !ok || len(c) != 2 {
		t.Errorf("sample_contracts = %v, want two", g["sample_contracts"])
	}
	if s, _ := g["last_seen"].(string); s == "" {
		t.Errorf("last_seen missing: %v", g)
	}
}

func TestALongContractIsCutInTheTextReportAndWholeInJSON(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	// Two bytes a character, so a cut by bytes would show.
	long := strings.Repeat("\u00e9", 300)
	seedLedger(t, home, time.Hour, long, "short")

	_, out, _ := recurrences(t, home)
	if want := "- " + strings.Repeat("\u00e9", 200) + "...\n"; !strings.Contains(out, want) {
		t.Errorf("text report does not cut the contract at 200 characters:\n%s", out)
	}
	if _, out, _ := recurrences(t, home, "--json"); !strings.Contains(out, long) {
		t.Errorf("--json does not carry the whole contract:\n%s", out)
	}
}

func TestRecurrencesFlagsNarrowTheReport(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	seedLedger(t, home, 40*24*time.Hour, "a", "b")

	for _, c := range []struct {
		name string
		args []string
		want bool
	}{
		{"default window is 30 days", nil, false},
		{"wider window", []string{"--days", "41"}, true},
		{"above the count", []string{"--days", "41", "--min", "3"}, false},
		{"another repo", []string{"--days", "41", "--repo", "o/other"}, false},
	} {
		code, out, errs := recurrences(t, home, c.args...)
		if code != 0 {
			t.Fatalf("%s: exit = %d, stderr = %q", c.name, code, errs)
		}
		if got := strings.Contains(out, "internal/x"); got != c.want {
			t.Errorf("%s: group shown = %v, want %v:\n%s", c.name, got, c.want, out)
		}
	}
}

func TestRecurrencesDefaultMinimumIsTwo(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	seedLedger(t, home, time.Hour, "only once")

	if _, out, _ := recurrences(t, home); strings.Contains(out, "internal/x") {
		t.Errorf("a single finding is not a recurrence:\n%s", out)
	}
	if _, out, _ := recurrences(t, home, "--min", "1"); !strings.Contains(out, "1 finding in 1 pull request,") {
		t.Errorf("--min 1 should show it:\n%s", out)
	}
}

func TestRecurrencesMinimumCountsDistinctPullRequests(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	state := filepath.Join(home, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	led, err := ledger.Open(filepath.Join(state, "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()
	f := ledger.Finding{Severity: "P1", Confidence: "high", Class: "leak", Dir: "internal/x", Contract: "close", Title: "t"}
	// One pull request pushed twice with the defect left in: three findings.
	for sha, fs := range map[string][]ledger.Finding{"a": {f, f}, "b": {f}} {
		err := led.Record(context.Background(), ledger.Entry{
			Repo: "o/r", PR: 1, HeadSHA: sha, ReviewID: "1", Engine: "muse", Findings: fs,
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	code, out, errs := recurrences(t, home)
	if want := "no finding group reached 2 pull requests in the last 30 days\n"; code != 0 || out != want {
		t.Errorf("exit = %d, out = %q, stderr = %q; want %q", code, out, errs, want)
	}
	_, out, _ = recurrences(t, home, "--min", "1")
	for _, want := range []string{"(at least 1 pull request per group)", "3 findings in 1 pull request,"} {
		if !strings.Contains(out, want) {
			t.Errorf("--min 1 output missing %q:\n%s", want, out)
		}
	}
}

func TestRecurrencesHelpSaysMinCountsPullRequests(t *testing.T) {
	_, _, errs := recurrences(t, t.TempDir(), "-h")
	if !strings.Contains(errs, "distinct pull requests") {
		t.Errorf("--min help does not say what it counts:\n%s", errs)
	}
}

func TestRecurrencesWithoutALedgerReportsNothingAndCreatesNothing(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))

	code, out, errs := recurrences(t, home)
	if code != 0 || !strings.Contains(out, "no finding") {
		t.Errorf("exit = %d, out = %q, stderr = %q", code, out, errs)
	}
	code, out, _ = recurrences(t, home, "--json")
	if code != 0 || strings.TrimSpace(out) != "[]" {
		t.Errorf("--json exit = %d, out = %q, want []", code, out)
	}
	if _, err := os.Stat(filepath.Join(home, "state")); !os.IsNotExist(err) {
		t.Errorf("a report created the state directory (stat error = %v)", err)
	}
}

func TestRecurrencesRejectsBadUsage(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	for _, args := range [][]string{
		{"--repo", "noslash"}, {"--repo", "o/r "}, {"--repo", " o/r"}, {"--repo", "o/ r"}, {"--repo", "o\t/r"},
		{"--repo", ""}, {"--days", "0"}, {"--days", "-1"}, {"--days", "36501"},
		{"--min", "0"}, {"--min", "x"}, {"extra"},
	} {
		if code, out, errs := recurrences(t, home, args...); code != 2 || errs == "" {
			t.Errorf("args %q: exit = %d, out = %q, stderr = %q; want 2 and a reason", args, code, out, errs)
		}
	}
}

func TestUsageListsRecurrences(t *testing.T) {
	var out bytes.Buffer
	run(context.Background(), []string{"help"}, environment{stdout: &out, stderr: &out})
	if !strings.Contains(out.String(), "recurrences") {
		t.Errorf("usage does not list recurrences:\n%s", out.String())
	}
}

// The whole path: an engine's finding is posted, recorded and reported.
func TestOnceThenRecurrencesReportsThePostedFinding(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	remote, base, head := gitFixture(t)
	srv, _ := prServer(t, base, head)
	bin := filepath.Join(t.TempDir(), "muse")
	script := `#!/bin/sh
echo '{"verdict":"fake","proof_tier":"unit","summary":[],"not_checked":[],"findings":[{"severity":"P1","confidence":"high","class":"leak","title":"t","file":"a.go","line":2,"quote":"var added = 2","contract":"must close","verification":"read","fix":"f"}]}'
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"once", "--repo", "o/r", "--engine", "muse"}, environment{
		stdout: &out, stderr: &errb, home: home, apiBase: srv.URL,
		remoteURL: func(string) string { return "file://" + remote },
		getenv:    func(k string) string { return map[string]string{"GH_TOKEN": token}[k] },
		lookPath:  func(string) (string, error) { return bin, nil },
	})
	if code != 0 {
		t.Fatalf("once exit = %d, stderr = %q", code, errb.String())
	}

	code, got, errs := recurrences(t, home, "--min", "1")
	if code != 0 || !strings.Contains(got, "must close") || !strings.Contains(got, "o/r") {
		t.Errorf("exit = %d, report = %q, stderr = %q", code, got, errs)
	}
}
