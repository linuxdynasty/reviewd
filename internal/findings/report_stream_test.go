package findings

import (
	"strings"
	"testing"
)

func rep(verdict string) string {
	return `{"verdict":"` + verdict + `","proof_tier":"unit","summary":[],"not_checked":[],"findings":[]}`
}

func TestAStreamOfReportsUsesTheLastOne(t *testing.T) {
	// A model that finishes a check after it has answered can send a revised
	// report. The revised one is its final answer.
	for name, in := range map[string]string{
		"two on separate lines": rep("first") + "\n" + rep("last"),
		"two back to back":      rep("first") + rep("last"),
		"blank lines between":   rep("first") + "\n\n  \n" + rep("last"),
		"three":                 rep("a") + "\n" + rep("b") + "\n" + rep("last"),
		"trailing whitespace":   rep("first") + "\n" + rep("last") + "\n\n",
	} {
		got, n, err := ParseAll([]byte(in))
		if err != nil || got.Verdict != "last" || n < 2 {
			t.Errorf("%s: ParseAll() = %q, %d, %v; want the last report of at least 2", name, got.Verdict, n, err)
		}
		if one, err := Parse([]byte(in)); err != nil || one.Verdict != "last" {
			t.Errorf("%s: Parse() = %q, %v; want the last report", name, one.Verdict, err)
		}
	}
	if got, n, err := ParseAll([]byte(rep("only") + "\n")); err != nil || got.Verdict != "only" || n != 1 {
		t.Errorf("one report: %q, %d, %v", got.Verdict, n, err)
	}
}

func TestAStreamOfReportsIsStillStrict(t *testing.T) {
	for name, in := range map[string]string{
		"text after the last":            rep("a") + "\n" + rep("b") + "\nand more",
		"text between":                   rep("a") + "\nthinking...\n" + rep("b"),
		"an object that is not a report": rep("a") + "\n" + `{"approve":true}`,
		"a second without a verdict":     rep("a") + "\n" + `{"findings":[]}`,
		"a first without a verdict":      `{"findings":[],"verdict":""}` + "\n" + rep("b"),
		"an array":                       rep("a") + "\n[]",
		"a string":                       rep("a") + "\n\"ok\"",
		"too many":                       strings.Repeat(rep("x")+"\n", maxReports+1),
	} {
		if _, _, err := ParseAll([]byte(in)); err == nil {
			t.Errorf("ParseAll(%s) succeeded, want an error", name)
		}
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("Parse(%s) succeeded, want an error", name)
		}
	}
	if _, n, err := ParseAll([]byte(strings.Repeat(rep("x")+"\n", maxReports))); err != nil || n != maxReports {
		t.Errorf("exactly %d reports: n=%d err=%v", maxReports, n, err)
	}
}

func TestEveryReportInAStreamIsCheckedForSize(t *testing.T) {
	big := strings.Repeat(rep("x")+"\n", 3) + strings.Repeat(" ", MaxReportBytes)
	if _, _, err := ParseAll([]byte(big)); err == nil {
		t.Error("an oversized stream was accepted")
	}
}
