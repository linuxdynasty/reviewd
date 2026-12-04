package proofreq

import (
	"fmt"
	"testing"
)

// path.Match accepts a range that runs backwards and matches nothing with it,
// so a class holding only that range would silently require nothing. Every such
// range is rejected, including inside a negated or longer class.
func TestAReversedClassRangeRejectsTheWholeFile(t *testing.T) {
	for _, pattern := range []string{"apps/a[z-a]", "apps/[z-a]x", "**/*.[9-0]", "a[^z-a]", "a[b-cz-a]", "[é-a]", "a[[-A]", "*[a]x[b-a]*"} {
		if _, err := compileGlob(pattern); err == nil {
			t.Errorf("compileGlob(%q) succeeded, want an error", pattern)
		}
		file := fmt.Sprintf("[[proof_rules]]\nid = \"ok\"\ntier = \"unit\"\nwhy = \"x\"\npaths = [\"a/**\"]\n"+
			"[[proof_rules]]\nid = \"dead\"\ntier = \"unit\"\nwhy = \"x\"\npaths = [%q]\n", pattern)
		if rules, err := ParseRepoFile([]byte(file)); err == nil || rules != nil {
			t.Errorf("ParseRepoFile(paths %q) = %d rules, %v, want none and an error", pattern, len(rules), err)
		}
	}
}

func TestOrdinaryClassesStillCompile(t *testing.T) {
	for _, pattern := range []string{"a[a-z]", "a[a-a]", "a[^0-9]", "a[abc]", "a[a-cx-z]", "[é-ü]", "a-[b]-c", "z-a", "[a]-[b]", "a[[a]", "a[a-z0]"} {
		if _, err := compileGlob(pattern); err != nil {
			t.Errorf("compileGlob(%q) error = %v", pattern, err)
		}
	}
}
