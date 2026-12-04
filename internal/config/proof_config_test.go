package config

import (
	"strings"
	"testing"
)

const proofTarget = `
[[targets]]
repo = "o/web"

[[targets.proof_rules]]
id = "console-e2e"
tier = "e2e"
why = "Console flows ran in Playwright."
paths = ["apps/console/**"]
check_patterns = ["playwright"]
require_artifact = ["screenshot"]
`

func TestTargetProofRulesParseAndResolve(t *testing.T) {
	cfg, err := Parse([]byte(proofTarget + "\n[[targets]]\nrepo = \"o/api\"\n"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	eff := cfg.Effective(cfg.Targets[0])
	if len(eff.ProofRules) != 1 || eff.ProofRules[0].ID != "console-e2e" || eff.ProofRules[0].Paths[0] != "apps/console/**" {
		t.Errorf("effective proof rules = %+v", eff.ProofRules)
	}
	if other := cfg.Effective(cfg.Targets[1]); len(other.ProofRules) != 0 {
		t.Errorf("a target without proof_rules resolved %+v, want none", other.ProofRules)
	}
}

func TestTargetProofRulesRejectUnknownKeysAndBadRules(t *testing.T) {
	for name, cfg := range map[string]string{
		"unknown rule key":  strings.Replace(proofTarget, "why =", "reason =", 1),
		"removal knob":      proofTarget + "skip = [\"race\"]\n",
		"built-in id":       strings.Replace(proofTarget, `id = "console-e2e"`, `id = "focused-tests"`, 1),
		"unknown tier":      strings.Replace(proofTarget, `tier = "e2e"`, `tier = "vibes"`, 1),
		"bad glob":          strings.Replace(proofTarget, `"apps/console/**"`, `"../x"`, 1),
		"unknown artifact":  strings.Replace(proofTarget, `["screenshot"]`, `["photo"]`, 1),
		"no paths":          strings.Replace(proofTarget, `paths = ["apps/console/**"]`, ``, 1),
		"duplicate rule id": proofTarget + "\n" + strings.SplitN(proofTarget, "\n\n", 2)[1],
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(cfg)); err == nil {
				t.Errorf("Parse() accepted:\n%s", cfg)
			}
		})
	}
}
