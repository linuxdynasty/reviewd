package config

import (
	"os"
	"strings"
	"testing"
)

// TestRunChecksDocsDoNotClaimASandboxEveryEngineHas reads the two places that
// tell an operator what run_checks exposes. Only some engines confine the
// shell, so each must say which do not.
func TestRunChecksDocsDoNotClaimASandboxEveryEngineHas(t *testing.T) {
	for _, tc := range []struct{ file, from, to, marker string }{
		{"config.go", "// RunChecks lets the engine", "RunChecks bool", "//"},
		{"../../reviewd.example.toml", "# Let the engine run the pull request's own tests", "run_checks = false", "#"},
	} {
		b, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		_, rest, ok := strings.Cut(string(b), tc.from)
		block, _, ok2 := strings.Cut(rest, tc.to)
		if !ok || !ok2 {
			t.Fatalf("%s: the run_checks comment was not found", tc.file)
		}
		text := strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(block, tc.marker, " ")), " "))
		for _, want := range []string{
			"depends on the engine",
			"claude, opencode and pi are not sandboxed",
			"cursor", "no network policy",
			"only instructions",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: the run_checks comment is missing %q", tc.file, want)
			}
		}
	}
}
