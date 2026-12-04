package review

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/findings"
	"github.com/linuxdynasty/reviewd/internal/ledger"
)

func TestReviewReturnsAcceptedFindingsAndNoRejectedOnes(t *testing.T) {
	inline := goodFinding
	// Line 1 is context, so a P3 there goes to the body.
	body := `{"severity":"P3","confidence":"low","class":"docs","title":"Body only",
 "file":"a.go","line":1,"quote":"package a","contract":"say why","verification":"read","fix":""}`
	rejected := strings.Replace(goodFinding, "var added = 2", "this line does not exist", 1)
	eng := &recordingEngine{out: report(inline + "," + body + "," + rejected)}
	r, _, _ := setup(t, eng)

	res, err := r.Review(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	want := []ledger.Finding{
		{Severity: "P1", Confidence: "high", Class: "false-green-proof", Dir: ".", Contract: "must assert", Title: "Asserts nothing"},
		{Severity: "P3", Confidence: "low", Class: "docs", Dir: ".", Contract: "say why", Title: "Body only"},
	}
	if !reflect.DeepEqual(res.Findings, want) {
		t.Errorf("Findings = %+v, want %+v", res.Findings, want)
	}
}

// The ledger keeps this text and `reviewd recurrences` prints it to a
// terminal, so it gets the treatment posted text gets for secrets and control
// characters.
func TestFindingsKeptForTheLedgerCarryNoSecretOrTerminalEscape(t *testing.T) {
	key := "AKIA" + strings.Repeat("A", 16)
	f := strings.NewReplacer(
		"false-green-proof", `leak\u001b[2J`+key,
		"Asserts nothing", `Key `+key+`\u001b]52;c;x\u0007`,
		"must assert", `no `+key+`\u009b31m`,
	).Replace(goodFinding)
	r, _, _ := setup(t, &recordingEngine{out: report(f)})

	res, err := r.Review(context.Background(), job)
	if err != nil || len(res.Findings) != 1 {
		t.Fatalf("Review() = %+v, %v", res, err)
	}
	got := res.Findings[0]
	for name, v := range map[string]string{"class": got.Class, "title": got.Title, "contract": got.Contract} {
		if strings.Contains(v, key) {
			t.Errorf("%s keeps a secret-shaped string: %q", name, v)
		}
		if strings.ContainsAny(v, "\x1b\x07\u009b") {
			t.Errorf("%s keeps a control character: %q", name, v)
		}
		if !strings.Contains(v, "[redacted secret]") {
			t.Errorf("%s = %q, want the redaction marked", name, v)
		}
	}
}

// A directory name comes from the pull request, so it is cleaned like the
// engine's text. The input skips validation, which would need the file to exist
// in the checkout.
func TestADirectoryKeptForTheLedgerCarriesNoSecretOrTerminalEscape(t *testing.T) {
	key := "AKIA" + strings.Repeat("A", 16)
	got := ledgerFindings(findings.Checked{Inline: []findings.Finding{{File: "x\x1b[2J/" + key + "/a.go"}}})
	if len(got) != 1 {
		t.Fatalf("ledgerFindings() = %+v, want one", got)
	}
	if want := "x[2J/[redacted secret]"; got[0].Dir != want {
		t.Errorf("Dir = %q, want %q", got[0].Dir, want)
	}
}

func TestFindingDirectoryIsTheCleanedParentOfTheFile(t *testing.T) {
	for file, want := range map[string]string{
		"a.go": ".", "./a.go": ".", "internal/x/a.go": "internal/x", "./internal/./x/a.go": "internal/x",
	} {
		if got := findingDir(file); got != want {
			t.Errorf("findingDir(%q) = %q, want %q", file, got, want)
		}
	}
}

// A bidi override or an invisible rune in kept text would reorder or hide parts
// of a printed report line.
func TestFindingsKeptForTheLedgerCarryNoHiddenOrReorderingRune(t *testing.T) {
	f := strings.NewReplacer(
		"false-green-proof", `le\u200bak\u202e`,
		"Asserts nothing", `Asserts\u2066 nothing\u2069`,
		"must assert", `must\u2028\u200fassert\u061c`,
	).Replace(goodFinding)
	r, _, _ := setup(t, &recordingEngine{out: report(f)})

	res, err := r.Review(context.Background(), job)
	if err != nil || len(res.Findings) != 1 {
		t.Fatalf("Review() = %+v, %v", res, err)
	}
	got := res.Findings[0]
	if got.Class != "leak" || got.Title != "Asserts nothing" || got.Contract != "must assert" {
		t.Errorf("class = %q, title = %q, contract = %q", got.Class, got.Title, got.Contract)
	}
	dir := ledgerFindings(findings.Checked{Inline: []findings.Finding{{File: "x\u202e/y\u200b/a.go"}}})
	if len(dir) != 1 || dir[0].Dir != "x/y" {
		t.Errorf("ledgerFindings() = %+v, want Dir \"x/y\"", dir)
	}
}
