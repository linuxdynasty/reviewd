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
