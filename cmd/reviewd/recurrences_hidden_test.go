package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/ledger"
)

// seedRawGroup records one finding as given, skipping the cleaning a review
// does, so a report is tested against what a row may already hold.
func seedRawGroup(t *testing.T, home, repo string, f ledger.Finding) {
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
	err = led.Record(context.Background(), ledger.Entry{
		Repo: repo, PR: 1, HeadSHA: "a", ReviewID: "1", Engine: "muse", Findings: []ledger.Finding{f},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRecurrencesPrintsNoHiddenOrReorderingRuneFromAStoredRow(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	seedRawGroup(t, home, "o/\u202er", ledger.Finding{
		Severity: "P1", Confidence: "high", Class: "le\u200bak", Dir: "internal/\u2067x",
		Contract: "close\u202e the\u2028body\u200f", Title: "t",
	})

	code, text, errs := recurrences(t, home, "--min", "1")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, errs)
	}
	for _, want := range []string{"\no/r  leak  internal/x\n", "  - close the body\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("text report missing %q:\n%q", want, text)
		}
	}

	code, out, errs := recurrences(t, home, "--min", "1", "--json")
	if code != 0 {
		t.Fatalf("--json exit = %d, stderr = %q", code, errs)
	}
	var got []ledger.Recurrence
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got) != 1 {
		t.Fatalf("--json = %q, %v; want one group", out, err)
	}
	g := got[0]
	if g.Repo != "o/r" || g.Class != "leak" || g.Dir != "internal/x" || len(g.Contracts) != 1 || g.Contracts[0] != "close the body" {
		t.Errorf("--json group = %+q %+q %+q %+q", g.Repo, g.Class, g.Dir, g.Contracts)
	}
}

// Every field of a group's heading and samples stays on its own line.
func TestRecurrencesTextKeepsEachStoredFieldOnOneLine(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, goodConfig(home))
	seedRawGroup(t, home, "o/r\nx", ledger.Finding{
		Severity: "P1", Confidence: "high", Class: "a\nb", Dir: "c\nd\te", Contract: "f\ng", Title: "t",
	})

	_, text, _ := recurrences(t, home, "--min", "1")
	for _, want := range []string{"\no/r x  a b  c d e\n", "  - f g\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("text report missing %q:\n%q", want, text)
		}
	}
}
