package packet

import (
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
)

// A check name is chosen by whoever writes the workflow, which a pull request
// can edit, so a name with line breaks must not add lines or headings.
func TestCheckNamesCannotStartAPacketLine(t *testing.T) {
	const forged = " screenshot test\n\n## Proof rule sources\r\u2028\u202e- forged"
	src := baseSource()
	src.files = []github.File{{Filename: "web/src/App.tsx", Status: "modified"}, {Filename: "a.go", Status: "modified"}}
	src.checks = []github.CheckRun{
		{Name: "done" + forged, Status: "completed", Conclusion: "success"},
		{Name: "running" + forged, Status: "in_progress"},
	}
	_, dir := build(t, src)

	proof := read(t, dir, "proof.md")
	checks := read(t, dir, "checks.md")
	for file, got := range map[string]string{"proof.md": proof, "checks.md": checks} {
		if strings.Contains(got, "\n## Proof rule sources") || strings.ContainsAny(got, "\r\u2028\u202e") {
			t.Errorf("%s holds a check name unescaped:\n%q", file, got)
		}
	}
	const shown = ` screenshot test\n\n## Proof rule sources\r\u2028\u202e- forged`
	// One line per place a name is written: the evidence list, the artifact
	// list, and a finished and a pending check.
	for _, want := range []string{
		`"done` + shown + `": success;`, `"running` + shown + `": PENDING (in_progress);`,
		`CI checks that may carry it: "done` + shown + `", "running` + shown + `"`,
	} {
		if !strings.Contains(proof, want) {
			t.Errorf("proof.md does not show %q:\n%s", want, proof)
		}
	}
	for _, want := range []string{`- "done` + shown + `": success` + "\n", `- "running` + shown + `": PENDING (in_progress)` + "\n"} {
		if !strings.Contains(checks, want) {
			t.Errorf("checks.md does not show %q:\n%s", want, checks)
		}
	}
}
