package prompt

import (
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/mdfloor"
)

// TestMethodAuditsEveryAddedEscapeHatch pins the rules of the escape-hatch
// audit: the failure class, the per-entry justification, and what to do in a
// review that was handed no list.
func TestMethodAuditsEveryAddedEscapeHatch(t *testing.T) {
	pins := map[string][]string{
		"core/60-hostile.md": {
			"| `workaround-or-suppression-creep` |",
			"If you were given an `escape-hatches.md` list, answer for every entry in it",
			"With no such list, search the added lines yourself",
			"One with no such justification is a finding of class `workaround-or-suppression-creep`",
			"A comment that only restates the suppression is not a justification",
		},
		"core/70-failure-classes.md": {
			"`workaround-or-suppression-creep`: an added lint suppression",
			"without a root-cause justification",
		},
		"daemon/20-packet.md": {
			"Read `escape-hatches.md`",
			"An entry is a lead, not a finding",
			"An empty or partial list does not show there are none",
		},
	}
	for _, p := range mdfloor.CheckPins(readModule, pins) {
		t.Error(p)
	}
}

func TestDaemonPromptNamesTheEscapeHatchFile(t *testing.T) {
	out, err := Build(inputs())
	if err != nil {
		t.Fatal(err)
	}
	posture := out[:strings.Index(out, "# Learn the repository")]
	if !strings.Contains(mdfloor.Normalize(posture), "proof.md, escape-hatches.md, and prior-reviews.md") {
		t.Error("the workspace description does not list escape-hatches.md among the packet files")
	}
	from, to := strings.Index(out, "# Bind the packet"), strings.Index(out, "# The full picture")
	if !strings.Contains(out[from:to], "Read `escape-hatches.md`") {
		t.Error("the packet step does not tell the engine to read escape-hatches.md")
	}
}
