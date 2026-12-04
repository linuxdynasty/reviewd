package prompt

import (
	"strings"
	"testing"
	"time"
)

// TestScratchVariableIsExportedBeforeItIsExpanded guards the shell form. In
// `D=/x cmd $D/y` the argument expands before the assignment applies, so $D is
// empty and the command works at the filesystem root.
func TestScratchVariableIsExportedBeforeItIsExpanded(t *testing.T) {
	in := inputs()
	in.RunChecks, in.ScratchDir = true, "/work/scratch"
	text := built(t, 30*time.Minute, true, false)
	wantAll(t, "run checks", text,
		"start each command with export d=/work/scratch;",
		"export d=/work/scratch; mkdir -p $d/tmp $d/gotmp",
		"export d=/work/scratch; gocache=$d/gocache timeout 300 go test ./pkg/changed")

	raw, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Count(raw, "D=/work/scratch")
	if exported := strings.Count(raw, "export D=/work/scratch;"); all != exported {
		t.Errorf("%d of %d assignments of D are not in the `export D=...;` form", all-exported, all)
	}
}

func TestRunChecksPromptRaisesTheShellToolsOwnTimeout(t *testing.T) {
	wantAll(t, "run checks", built(t, 30*time.Minute, true, false),
		"also raise your shell tool's own timeout to match",
		"it may default to a shorter one")
}

// TestACutProofRequirementStillGetsItsRow matches the retry on omitted proof
// rows: a report that drops one is rejected and the whole review runs again.
func TestACutProofRequirementStillGetsItsRow(t *testing.T) {
	for _, run := range []bool{true, false} {
		wantAll(t, "time budget", built(t, 30*time.Minute, run, false),
			"a proof requirement you cut for time still needs its proof row, marked skipped, with the reason")
	}
}
