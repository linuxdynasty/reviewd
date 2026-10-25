package review

import (
	"context"
	"strings"
	"testing"
)

func TestAnUnparsableReportIsLoggedSoTheFailureCanBeDiagnosed(t *testing.T) {
	// A long review that ends in "unexpected text after the report" cannot be
	// diagnosed from the error alone: the output is gone once the run ends.
	r, _, buf := leakySetup(t, &recordingEngine{out: append(report(""), "\n\nSummary of what I did: nothing else"...)})
	_, err := r.Review(context.Background(), job)
	if err == nil {
		t.Fatal("Review() accepted a report followed by text")
	}
	log := buf.String()
	for _, want := range []string{"engine output unusable", "output_bytes=", "Summary of what I did", "verdict"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q:\n%s", want, log)
		}
	}
}

func TestAnUnparsableReportThatCarriesACredentialIsLoggedWithoutIt(t *testing.T) {
	r, _, buf := leakySetup(t, &recordingEngine{out: append(report(""), (" trailing " + logToken)...)})
	_, err := r.Review(context.Background(), job)
	if err == nil {
		t.Fatal("Review() accepted a report followed by text")
	}
	assertNoToken(t, "the log", buf.String())
	assertNoToken(t, "the returned error", err.Error())
	if !strings.Contains(buf.String(), "output_bytes=") {
		t.Errorf("the log lost the size of the output:\n%s", buf.String())
	}
}

func TestALongUnparsableReportIsLoggedOnlyInPart(t *testing.T) {
	r, _, buf := leakySetup(t, &recordingEngine{out: append(report(""), (" " + strings.Repeat("x", 50000))...)})
	_, _ = r.Review(context.Background(), job)
	if n := buf.Len(); n > 4000 {
		t.Errorf("the log took %d bytes for one failed review, want a bounded excerpt", n)
	}
}

func TestACredentialSplitAcrossTheHeadAndTheTailIsNotLogged(t *testing.T) {
	// Each end looks clean on its own, but printed in one log entry the two
	// halves hand a reader the whole token. Hyphens keep the halves from reading
	// as one string, as the credential guard also normalizes.
	first, rest := logToken[:20], logToken[20:]
	head := strings.Repeat("h", excerptBytes-len("-/")-len(first)) + "-/" + first
	tail := "-/" + rest + strings.Repeat("t", excerptBytes-len("-/")-len(rest))
	raw := []byte(head + strings.Repeat("m", 400) + tail)
	r, _, buf := leakySetup(t, &recordingEngine{out: raw})
	_, _ = r.Review(context.Background(), job)
	if log := buf.String(); strings.Contains(log, first) && strings.Contains(log, rest) {
		t.Errorf("the log carries both halves of the token:\n%s", log)
	}
	if !strings.Contains(buf.String(), "output_bytes=") {
		t.Errorf("the log lost the size of the output:\n%s", buf.String())
	}
}

func TestTheLogShowsWhatFollowsTheFirstReportWhenItIsFarFromBothEnds(t *testing.T) {
	// The head and tail excerpts miss text in the middle of a long output, which
	// is where a second report or a closing remark would sit.
	first := `{"verdict":"` + strings.Repeat("v", 1500) + `","proof_tier":"t","summary":[],"not_checked":[],"findings":[]}`
	raw := []byte(first + "\nSECOND-VALUE-MARKER" + strings.Repeat("x", 2000))
	r, _, buf := leakySetup(t, &recordingEngine{out: raw})
	_, _ = r.Review(context.Background(), job)
	if log := buf.String(); !strings.Contains(log, "SECOND-VALUE-MARKER") || !strings.Contains(log, "output_after_report=") {
		t.Errorf("the log does not show what follows the first report:\n%s", log)
	}
}

func TestACredentialRightAfterTheFirstReportIsNotLogged(t *testing.T) {
	first := `{"verdict":"` + strings.Repeat("v", 1500) + `","proof_tier":"t","summary":[],"not_checked":[],"findings":[]}`
	raw := []byte(first + "\n" + logToken + strings.Repeat("x", 2000))
	r, _, buf := leakySetup(t, &recordingEngine{out: raw})
	_, _ = r.Review(context.Background(), job)
	assertNoToken(t, "the log", buf.String())
}

// firstReport is a complete report whose verdict is padded so the report is n
// bytes long. padAt places text at the end of the verdict, which is where the
// first JSON value ends minus the fixed suffix.
func firstReport(n int, atEnd string) string {
	const suffix = `","proof_tier":"t","summary":[],"not_checked":[],"findings":[]}`
	prefix := `{"verdict":"`
	fill := n - len(prefix) - len(atEnd) - len(suffix)
	return prefix + strings.Repeat("v", fill) + atEnd + suffix
}

func TestACredentialAsAJSONKeyIsNotLoggedOrReturned(t *testing.T) {
	// The strict decoder names an unknown field in its error, and the field name
	// is the engine's text.
	r, _, buf := leakySetup(t, &recordingEngine{out: []byte(`{"` + logToken + `":1}`)})
	_, err := r.Review(context.Background(), job)
	if err == nil {
		t.Fatal("Review() accepted a report with an unknown field")
	}
	assertNoToken(t, "the log", buf.String())
	assertNoToken(t, "the returned error", err.Error())
}

func TestACredentialSplitBetweenTheHeadAndTheTailIsNotLoggedWhenTheFirstReportParses(t *testing.T) {
	// With a complete first report the log also carries a third excerpt, and
	// the check must join the excerpts in every order a reader could.
	first, rest := logToken[:20], logToken[20:]
	body := `{"verdict":"` + strings.Repeat("h", excerptBytes-len("-/")-len(first)-len(`{"verdict":"`)) + "-/" + first
	whole := body + strings.Repeat("v", 400) + `","proof_tier":"t","summary":[],"not_checked":[],"findings":[]}`
	tail := "-/" + rest + strings.Repeat("t", excerptBytes-len("-/")-len(rest))
	raw := []byte(whole + "\n" + strings.Repeat("m", 800) + tail)
	r, _, buf := leakySetup(t, &recordingEngine{out: raw})
	_, _ = r.Review(context.Background(), job)
	if log := buf.String(); strings.Contains(log, first) && strings.Contains(log, rest) {
		t.Errorf("the log carries both halves of the token:\n%s", log)
	}
}

func TestACredentialSplitBetweenTheTailAndTheAfterReportExcerptIsNotLogged(t *testing.T) {
	first, rest := logToken[:20], logToken[20:]
	// The after-report excerpt starts 100 bytes before the first report ends, so
	// the second half sits exactly there, with filler to the end of the verdict.
	const suffixLen = len(`","proof_tier":"t","summary":[],"not_checked":[],"findings":[]}`)
	whole := firstReport(2000, "-/"+rest+strings.Repeat("p", 100-len("-/")-len(rest)-suffixLen))
	raw := []byte(whole + "\n" + strings.Repeat("m", 3000) + "-/" + first)
	r, _, buf := leakySetup(t, &recordingEngine{out: raw})
	_, _ = r.Review(context.Background(), job)
	if log := buf.String(); strings.Contains(log, first) && strings.Contains(log, rest) {
		t.Errorf("the log carries both halves of the token:\n%s", log)
	}
}

func TestACredentialAsARejectedFindingSeverityIsNotLogged(t *testing.T) {
	bad := `{"severity":"` + logToken + `","confidence":"high","class":"false-green-proof","title":"t",
 "file":"missing.go","line":9,"quote":"nothing","contract":"c","verification":"v","fix":"f"}`
	r, _, buf := leakySetup(t, &recordingEngine{out: report(bad)})
	_, _ = r.Review(context.Background(), job)
	assertNoToken(t, "the log", buf.String())
}

func TestACredentialOnlyInTheDecoderErrorIsNotLoggedOrReturned(t *testing.T) {
	// The unknown key sits in the middle of a long output, outside the head, the
	// tail and the bytes around the first value, so only the decoder's error holds it.
	raw := []byte(`{"verdict":"` + strings.Repeat("v", 1000) + `","` + logToken + `":1,"proof_tier":"` + strings.Repeat("w", 1000) + `"}`)
	r, _, buf := leakySetup(t, &recordingEngine{out: raw})
	_, err := r.Review(context.Background(), job)
	if err == nil {
		t.Fatal("Review() accepted a report with an unknown field")
	}
	assertNoToken(t, "the log", buf.String())
	assertNoToken(t, "the returned error", err.Error())
}
