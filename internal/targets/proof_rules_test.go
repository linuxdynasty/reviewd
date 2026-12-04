package targets

import (
	"context"
	"testing"
)

func TestResolveCarriesEachTargetsProofRules(t *testing.T) {
	cfg := parse(t, `
[[targets]]
org = "o"

[[targets]]
repo = "o/web"

[[targets.proof_rules]]
id = "console-e2e"
tier = "e2e"
why = "Console flows ran in Playwright."
paths = ["apps/console/**"]
`)
	got, err := Resolve(context.Background(), cfg, fakeLister{orgs: map[string][]Repo{"o": {{FullName: "o/web"}, {FullName: "o/api"}}}})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Resolved{}
	for _, r := range got {
		byName[r.FullName] = r
	}
	if rules := byName["o/web"].ProofRules; len(rules) != 1 || rules[0].ID != "console-e2e" {
		t.Errorf("o/web proof rules = %+v, want the repo target's rule", rules)
	}
	if rules := byName["o/api"].ProofRules; len(rules) != 0 {
		t.Errorf("o/api proof rules = %+v, want none", rules)
	}
}

// The README says the two rule lists are not merged: a repo target with no
// proof_rules leaves its repository without the org target's rules.
func TestARepoTargetReplacesTheOrgTargetsProofRules(t *testing.T) {
	cfg := parse(t, `
[[targets]]
org = "o"

[[targets.proof_rules]]
id = "org-soak"
tier = "e2e"
why = "Soak ran."
paths = ["**"]

[[targets]]
repo = "o/web"
`)
	got, err := Resolve(context.Background(), cfg, fakeLister{orgs: map[string][]Repo{"o": {{FullName: "o/web"}, {FullName: "o/api"}}}})
	if err != nil {
		t.Fatal(err)
	}
	rules := map[string]int{}
	for _, r := range got {
		rules[r.FullName] = len(r.ProofRules)
	}
	if rules["o/api"] != 1 || rules["o/web"] != 0 {
		t.Errorf("proof rule counts = %v, want the org rule on o/api only", rules)
	}
}
