package proofreq

import (
	"os"
	"strings"
	"testing"
)

// TestTheREADMEExampleParses keeps the documented .reviewd.toml example valid.
func TestTheREADMEExampleParses(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "## Repository proof rules")
	if !ok {
		t.Fatal("README has no repository proof rules section")
	}
	_, rest, ok := strings.Cut(section, "```toml\n")
	if !ok {
		t.Fatal("the section has no toml example")
	}
	example, _, _ := strings.Cut(rest, "```")
	rules, err := ParseRepoFile([]byte(example))
	if err != nil {
		t.Fatalf("README example does not parse: %v\n%s", err, example)
	}
	if len(rules) != 1 || rules[0].ID != "console-e2e" {
		t.Errorf("README example rules = %+v", rules)
	}
}
