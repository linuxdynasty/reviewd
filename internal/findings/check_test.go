package findings

import (
	"fmt"
	"strings"
	"testing"
)

type fakeSource map[string][]string

func (f fakeSource) Lines(path string) ([]string, bool) {
	l, ok := f[path]
	return l, ok
}

var fileA = []string{
	"package a",
	"var added = 2",
	"var also = 3",
	"func keep() {}",
	"// padding 5", "// padding 6", "// padding 7", "// padding 8", "// padding 9",
	"// padding 10", "// padding 11", "// padding 12", "// padding 13", "// padding 14",
	"// padding 15", "// padding 16", "// padding 17", "// padding 18", "// padding 19",
	"// padding 20", "// padding 21", "// padding 22",
	"func far() { danger() }", // line 23
}

func good() Finding {
	return Finding{
		Severity: "P1", Confidence: "high", Class: "false-green-proof", Title: "Test asserts nothing",
		File: "a.go", Line: 2, Quote: "var added = 2",
		Contract: "The test must fail when the behavior breaks.", Verification: "Read a_test.go and searched for callers with rg.",
		Fix: "Assert on the returned value.",
	}
}

func check(fs ...Finding) Checked {
	return Check(Report{Findings: fs}, ParseDiff(sampleDiff), fakeSource{"a.go": fileA})
}

func TestCheckAcceptsEvidencedFindingInsideTheDiffAsInline(t *testing.T) {
	got := check(good())
	if len(got.Inline) != 1 || len(got.BodyOnly) != 0 || len(got.Rejected) != 0 {
		t.Fatalf("got %+v, want one inline finding", got)
	}
}

func TestCheckPlacesFindingOutsideTheDiffInTheBody(t *testing.T) {
	// A caller the diff did not touch is the most valuable kind of finding, but
	// GitHub cannot anchor an inline comment there.
	f := good()
	f.Line, f.Quote = 15, "// padding 15"
	got := check(f)
	if len(got.BodyOnly) != 1 || len(got.Inline) != 0 || len(got.Rejected) != 0 {
		t.Fatalf("got %+v, want one body-only finding", got)
	}
}

func TestCheckRejectsFindingsWithoutEvidence(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Finding)
		reason string
	}{
		{"bad severity", func(f *Finding) { f.Severity = "P4" }, "severity"},
		{"bad confidence", func(f *Finding) { f.Confidence = "certain" }, "confidence"},
		{"no title", func(f *Finding) { f.Title = " " }, "title"},
		{"no quote", func(f *Finding) { f.Quote = "" }, "quote"},
		{"no verification note", func(f *Finding) { f.Verification = "" }, "verification"},
		{"no contract", func(f *Finding) { f.Contract = "" }, "contract"},
		{"zero line", func(f *Finding) { f.Line = 0 }, "line"},
		{"line past end of file", func(f *Finding) { f.Line = 500 }, "line"},
		{"unknown file", func(f *Finding) { f.File = "missing.go" }, "file"},
		{"fabricated quote", func(f *Finding) { f.Quote = "this text is not in the file" }, "quote"},
		{"quote far from the line", func(f *Finding) { f.Line = 2; f.Quote = "func far() { danger() }" }, "quote"},
		{"title too long", func(f *Finding) { f.Title = strings.Repeat("x", 300) }, "too long"},
		{"verification too long", func(f *Finding) { f.Verification = strings.Repeat("x", 5000) }, "too long"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := good()
			tt.mutate(&f)
			got := check(f)
			if len(got.Inline)+len(got.BodyOnly) != 0 || len(got.Rejected) != 1 {
				t.Fatalf("got %+v, want the finding rejected", got)
			}
			if !strings.Contains(got.Rejected[0].Reason, tt.reason) {
				t.Errorf("reason = %q, want it to mention %q", got.Rejected[0].Reason, tt.reason)
			}
		})
	}
}

func TestCheckRejectsPathsOutsideTheWorktree(t *testing.T) {
	// A finding that quotes a file outside the checkout would publish it.
	for _, p := range []string{"/etc/passwd", "../secrets.env", "a/../../x", "a\\b", "a\x00b", ""} {
		f := good()
		f.File = p
		got := Check(Report{Findings: []Finding{f}}, ParseDiff(sampleDiff), fakeSource{p: {"x"}, "a.go": fileA})
		if len(got.Rejected) != 1 || !strings.Contains(got.Rejected[0].Reason, "file") {
			t.Errorf("path %q: got %+v, want rejection for the file path", p, got)
		}
	}
}

func TestCheckMatchesQuotesIgnoringWhitespace(t *testing.T) {
	f := good()
	f.Quote = "var   added\t=  2"
	if got := check(f); len(got.Rejected) != 0 {
		t.Errorf("got %+v, want reflowed whitespace in a quote accepted", got)
	}
	f.Line, f.Quote = 1, "package a\nvar added = 2"
	if got := check(f); len(got.Rejected) != 0 {
		t.Errorf("got %+v, want a multi-line quote spanning adjacent lines accepted", got)
	}
}

func TestCheckDropsDuplicates(t *testing.T) {
	got := check(good(), good())
	if len(got.Inline) != 1 || len(got.Rejected) != 1 || !strings.Contains(got.Rejected[0].Reason, "duplicate") {
		t.Errorf("got %+v, want the repeat rejected as a duplicate", got)
	}
}

func TestCheckCapsTheNumberOfFindingsKeepingTheMostSevere(t *testing.T) {
	var fs []Finding
	for i := 0; i < MaxFindings+5; i++ {
		f := good()
		f.Severity = "P2"
		f.Title = fmt.Sprintf("minor %d", i)
		fs = append(fs, f)
	}
	p0 := good()
	p0.Severity, p0.Title = "P0", "the one that matters"
	fs = append(fs, p0) // last in the list, must still survive the cap
	got := check(fs...)
	if len(got.Inline)+len(got.BodyOnly) != MaxFindings {
		t.Errorf("kept %d, want %d", len(got.Inline)+len(got.BodyOnly), MaxFindings)
	}
	if c := got.Counts(); c.P0 != 1 {
		t.Errorf("counts = %+v, want the P0 kept", c)
	}
}

func TestCountsAndBlockingRejections(t *testing.T) {
	p1, p2 := good(), good()
	p2.Severity, p2.Title = "P2", "style"
	bad := good()
	bad.Severity, bad.Title, bad.Quote = "P0", "fabricated", "not in the file"
	got := check(p1, p2, bad)
	c := got.Counts()
	if c.P0 != 0 || c.P1 != 1 || c.P2 != 1 {
		t.Errorf("counts = %+v, want P1=1 P2=1 from accepted findings only", c)
	}
	if got.RejectedBlocking() != 1 {
		t.Errorf("RejectedBlocking = %d, want 1: a rejected P0 must stop an all-clear", got.RejectedBlocking())
	}
}

func TestParseIsStrict(t *testing.T) {
	good := `{"verdict":"ok","proof_tier":"unit","summary":["a"],"not_checked":[],"findings":[]}`
	if _, err := Parse([]byte(good)); err != nil {
		t.Fatalf("Parse(valid) error = %v", err)
	}
	for name, in := range map[string]string{
		"unknown field":   `{"verdict":"ok","findings":[],"approve":true}`,
		"not json":        `Looks good to me!`,
		"trailing text":   good + ` and more`,
		"wrong type":      `{"verdict":"ok","findings":"none"}`,
		"empty":           ``,
		"missing verdict": `{"findings":[]}`,
	} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("Parse(%s) succeeded, want an error", name)
		}
	}
	if _, err := Parse([]byte(good + strings.Repeat(" ", MaxReportBytes))); err == nil {
		t.Error("Parse(oversized) succeeded, want an error")
	}
}

func TestCheckRejectsControlCharactersInPathsAndOversizedOrMissingClass(t *testing.T) {
	for _, p := range []string{"a\n@victim.go", "a\tb.go", "a\x1b[31m.go", "a\u0085b.go"} {
		f := good()
		f.File = p
		got := Check(Report{Findings: []Finding{f}}, ParseDiff(sampleDiff), fakeSource{p: {"var added = 2"}})
		if len(got.Rejected) != 1 || !strings.Contains(got.Rejected[0].Reason, "file") {
			t.Errorf("path %q: got %+v, want rejection for the file path", p, got)
		}
	}
	f := good()
	f.Class = strings.Repeat("c", 101)
	if got := check(f); len(got.Rejected) != 1 || !strings.Contains(got.Rejected[0].Reason, "class") {
		t.Errorf("long class: %+v", got)
	}
	f = good()
	f.Class = " "
	if got := check(f); len(got.Rejected) != 1 || !strings.Contains(got.Rejected[0].Reason, "class") {
		t.Errorf("blank class: %+v", got)
	}
}

func TestP3IsAcceptedCountedAndNeverInline(t *testing.T) {
	p3 := good()
	p3.Severity, p3.Title = "P3", "typo in a comment"
	got := check(p3, good())
	if c := got.Counts(); c.P3 != 1 || c.P1 != 1 {
		t.Errorf("counts = %+v, want P1=1 P3=1", c)
	}
	// A P3 on a diff line would open a review thread, and an open thread can
	// block a merge, so it goes in the body even though its line is in the diff.
	for _, f := range got.Inline {
		if f.Severity == "P3" {
			t.Errorf("P3 became an inline comment: %+v", f)
		}
	}
	if len(got.BodyOnly) != 1 || got.BodyOnly[0].Severity != "P3" {
		t.Errorf("BodyOnly = %+v, want the P3", got.BodyOnly)
	}
	if got.RejectedBlocking() != 0 {
		t.Error("a P3 must never count as blocking")
	}
}
