package proofreq

import (
	"strings"
	"testing"
)

const validRepoFile = `
[[proof_rules]]
id = "console-e2e"
tier = "end-to-end or deployed"
why = "Console flows ran in Playwright."
paths = ["apps/console/**"]
check_patterns = ["playwright"]
require_artifact = ["screenshot"]
`

func TestParseRepoFileReadsRules(t *testing.T) {
	got, err := ParseRepoFile([]byte(validRepoFile))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "console-e2e" || got[0].Source != SourceRepository {
		t.Errorf("rules = %+v", got)
	}
}

func TestParseRepoFileAcceptsAnEmptyFile(t *testing.T) {
	got, err := ParseRepoFile(nil)
	if err != nil || len(got) != 0 {
		t.Errorf("ParseRepoFile(empty) = %v, %v; want no rules and no error", got, err)
	}
}

func TestParseRepoFileRejectsUnknownKeys(t *testing.T) {
	for name, body := range map[string]string{
		"top level":      "proof_rulez = []\n",
		"inside a rule":  strings.Replace(validRepoFile, "why =", "whyy =", 1),
		"a removal knob": validRepoFile + "\ndisable_builtin = [\"race\"]\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseRepoFile([]byte(body)); err == nil || !strings.Contains(err.Error(), "unknown") {
				t.Errorf("error = %v, want an unknown key error", err)
			}
		})
	}
}

func TestParseRepoFileRejectsBadTOMLAndOversizedFiles(t *testing.T) {
	if _, err := ParseRepoFile([]byte("[[proof_rules]\n")); err == nil {
		t.Error("malformed TOML parsed")
	}
	if _, err := ParseRepoFile([]byte(`proof_rules = "x"`)); err == nil {
		t.Error("wrong type parsed")
	}
	big := validRepoFile + "#" + strings.Repeat("x", MaxRepoFileBytes)
	if _, err := ParseRepoFile([]byte(big)); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("oversized file error = %v, want a size error", err)
	}
}

func TestParseRepoFileValidatesRules(t *testing.T) {
	body := strings.Replace(validRepoFile, `id = "console-e2e"`, `id = "race"`, 1)
	if _, err := ParseRepoFile([]byte(body)); err == nil || !strings.Contains(err.Error(), "built-in") {
		t.Errorf("error = %v, want a built-in id collision", err)
	}
}
