package config

import (
	"strings"
	"testing"
)

func TestReasoningEffortDefaultsAndOverrides(t *testing.T) {
	cfg, err := Parse([]byte(minimalOrg))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if cfg.Defaults.ReasoningEffort != "" {
		t.Fatalf("Defaults.ReasoningEffort = %q, want empty", cfg.Defaults.ReasoningEffort)
	}
	if eff := cfg.Effective(cfg.Targets[0]); eff.ReasoningEffort != "" {
		t.Fatalf("Effective().ReasoningEffort = %q, want empty", eff.ReasoningEffort)
	}

	raw := []byte(`
[defaults]
reasoning_effort = "xhigh"

[[targets]]
org = "my-org"

[[targets]]
repo = "my-org/fast"
reasoning_effort = "medium"
`)
	cfg, err = Parse(raw)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if eff := cfg.Effective(cfg.Targets[0]); eff.ReasoningEffort != "xhigh" {
		t.Errorf("org Effective().ReasoningEffort = %q, want xhigh", eff.ReasoningEffort)
	}
	if eff := cfg.Effective(cfg.Targets[1]); eff.ReasoningEffort != "medium" {
		t.Errorf("repo Effective().ReasoningEffort = %q, want medium", eff.ReasoningEffort)
	}
}

func TestReasoningEffortAcceptsAllSupportedLevels(t *testing.T) {
	for _, level := range []string{"", "off", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"} {
		t.Run("level_"+level, func(t *testing.T) {
			raw := "[defaults]\nreasoning_effort = \"" + level + "\"\n[[targets]]\nrepo = \"o/r\"\n"
			cfg, err := Parse([]byte(raw))
			if err != nil {
				t.Fatalf("Parse(%q) error = %v", level, err)
			}
			if cfg.Defaults.ReasoningEffort != level {
				t.Errorf("Defaults.ReasoningEffort = %q, want %q", cfg.Defaults.ReasoningEffort, level)
			}
		})
	}
}

func TestReasoningEffortValidationRejectsInvalidValues(t *testing.T) {
	cases := []struct {
		name    string
		toml    string
		wantErr string
	}{
		{
			name:    "invalid defaults value",
			toml:    "[defaults]\nreasoning_effort = \"xtra-high\"\n[[targets]]\nrepo = \"o/r\"\n",
			wantErr: "defaults.reasoning_effort",
		},
		{
			name:    "uppercase rejected",
			toml:    "[defaults]\nreasoning_effort = \"XHIGH\"\n[[targets]]\nrepo = \"o/r\"\n",
			wantErr: "defaults.reasoning_effort",
		},
		{
			name:    "flag-like value rejected",
			toml:    "[defaults]\nreasoning_effort = \"--ultra\"\n[[targets]]\nrepo = \"o/r\"\n",
			wantErr: "defaults.reasoning_effort",
		},
		{
			name:    "invalid target value",
			toml:    "[[targets]]\nrepo = \"o/r\"\nreasoning_effort = \"turbo\"\n",
			wantErr: "reasoning_effort",
		},
		{
			name:    "typo in key is unknown field",
			toml:    "[defaults]\nreasoning = \"xhigh\"\n[[targets]]\nrepo = \"o/r\"\n",
			wantErr: "reasoning",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.toml))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Parse() error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}
