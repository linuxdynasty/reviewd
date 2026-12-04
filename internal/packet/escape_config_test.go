package packet

import (
	"strings"
	"testing"
)

// A closed block comment in front of a setting does not make the line a comment.
func TestScanJudgesAConfigLineAfterItsLeadingBlockComments(t *testing.T) {
	for _, line := range []string{
		"  /* temp */ ignores: ['src/**'],",
		"/* a */ /* b */ ignores: ['src/**'],",
		"/**/ignores: ['src/**'],",
		// A long comment must not push the setting out of the excerpt.
		"  /* " + strings.Repeat("reason ", 60) + "*/ ignores: ['src/**'],",
	} {
		got := scanEscapeHatches(newFileDiff("eslint.config.js", line), nil)
		if len(got) != 1 || got[0].Kind != linterConfig || !strings.Contains(got[0].Text, "ignores: ['src/**'],") {
			t.Errorf("%.60q: got %+v, want one linter-config entry showing the setting", line, got)
		}
	}
}

func TestScanIgnoresConfigLinesThatAreOnlyComments(t *testing.T) {
	for _, line := range []string{
		"/* only */",
		"  /* a */ /* b */  ",
		"/* a */ // ignores: []",
		"/* a */ },",
		"/* ignores: []",
		"/*/ ignores: []",
		"/* a */ /* ignores: []",
		"/* a */ # ignores: []",
		" * ignores: []",
		"*/",
	} {
		if got := scanEscapeHatches(newFileDiff("eslint.config.js", line), nil); len(got) != 0 {
			t.Errorf("%q: got %+v, want nothing", line, got)
		}
	}
}
