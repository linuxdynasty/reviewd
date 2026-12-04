package proofreq

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func uiRule() Rule {
	return Rule{
		ID:              "console-e2e",
		Tier:            "e2e",
		Why:             "The console flow ran\n  in Playwright.",
		Paths:           []string{"apps/console/**"},
		CheckPatterns:   []string{"Playwright"},
		RequireArtifact: []string{"screenshot"},
	}
}

func TestCompileNormalizesAValidRule(t *testing.T) {
	got, err := Compile([]Rule{uiRule()}, SourceRepository)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("compiled %d rules, want 1", len(got))
	}
	r := got[0].Requirement
	if r.ID != "console-e2e" || r.Tier != "end-to-end or deployed" || r.Source != SourceRepository {
		t.Errorf("requirement = %+v", r)
	}
	if r.Why != "The console flow ran in Playwright." {
		t.Errorf("why = %q, want whitespace collapsed to one line", r.Why)
	}
	if !slices.Equal(r.CheckPatterns, []string{"playwright"}) {
		t.Errorf("check patterns = %v, want lowercased", r.CheckPatterns)
	}
	if !slices.Equal(r.Artifacts, []string{"screenshot"}) {
		t.Errorf("artifacts = %v", r.Artifacts)
	}
}

func TestCompileRejectsUnsafeOrAmbiguousRules(t *testing.T) {
	cases := map[string]func(*Rule){
		"built-in id":                     func(r *Rule) { r.ID = "focused-tests" },
		"built-in ui id":                  func(r *Rule) { r.ID = "ui-runtime" },
		"uppercase id":                    func(r *Rule) { r.ID = "Console" },
		"id with space":                   func(r *Rule) { r.ID = "a b" },
		"empty id":                        func(r *Rule) { r.ID = "" },
		"long id":                         func(r *Rule) { r.ID = strings.Repeat("a", 65) },
		"unknown tier":                    func(r *Rule) { r.Tier = "vibes" },
		"empty why":                       func(r *Rule) { r.Why = " \n " },
		"control char in why":             func(r *Rule) { r.Why = "a\x1bb" },
		"long why":                        func(r *Rule) { r.Why = strings.Repeat("w", MaxWhyRunes+1) },
		"bidi override in why":            func(r *Rule) { r.Why = "a\u202eb" },
		"zero width in why":               func(r *Rule) { r.Why = "a\u200bb" },
		"control in check pattern":        func(r *Rule) { r.CheckPatterns = []string{"a\x1bb"} },
		"bidi override in check pattern":  func(r *Rule) { r.CheckPatterns = []string{"a\u202eb"} },
		"line separator in check pattern": func(r *Rule) { r.CheckPatterns = []string{"a\u2028b"} },
		"no paths":                        func(r *Rule) { r.Paths = nil },
		"absolute path":                   func(r *Rule) { r.Paths = []string{"/etc/**"} },
		"dotdot path":                     func(r *Rule) { r.Paths = []string{"apps/../x"} },
		"empty segment":                   func(r *Rule) { r.Paths = []string{"apps//x"} },
		"trailing slash":                  func(r *Rule) { r.Paths = []string{"apps/"} },
		"mixed double star":               func(r *Rule) { r.Paths = []string{"apps/a**"} },
		"bad bracket":                     func(r *Rule) { r.Paths = []string{"apps/[a"} },
		"backslash":                       func(r *Rule) { r.Paths = []string{`apps\x`} },
		"too many paths":                  func(r *Rule) { r.Paths = slices.Repeat([]string{"a"}, MaxPathsPerRule+1) },
		"empty check pattern":             func(r *Rule) { r.CheckPatterns = []string{" "} },
		"unknown artifact":                func(r *Rule) { r.RequireArtifact = []string{"vibes"} },
		"duplicate artifact":              func(r *Rule) { r.RequireArtifact = []string{"snapshot", "snapshot"} },
		"too many check pattern": func(r *Rule) {
			r.CheckPatterns = slices.Repeat([]string{"x"}, MaxCheckPatternsPerRule+1)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := uiRule()
			mutate(&r)
			if _, err := Compile([]Rule{r}, SourceRepository); err == nil {
				t.Errorf("Compile(%+v) succeeded, want an error", r)
			}
		})
	}
}

func TestCompileKeepsPrintableTextInAnyScript(t *testing.T) {
	r := uiRule()
	r.Why = "Évaluation: 合約 passed ✅"
	r.CheckPatterns = []string{"测试 é2e"}
	got, err := Compile([]Rule{r}, SourceRepository)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Why != r.Why || !slices.Equal(got[0].CheckPatterns, r.CheckPatterns) {
		t.Errorf("requirement = %+v, want the text unchanged", got[0].Requirement)
	}
}

func TestCompileRejectsDuplicateIDs(t *testing.T) {
	a, b := uiRule(), uiRule()
	b.Paths = []string{"other/**"}
	if _, err := Compile([]Rule{a, b}, SourceOperator); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("Compile(duplicate ids) error = %v, want a duplicate id error", err)
	}
}

func TestCompileCapsRulesPerSourceSoProofRowsAreNeverTruncated(t *testing.T) {
	for src, limit := range map[Source]int{SourceRepository: MaxRepositoryRules, SourceOperator: MaxOperatorRules} {
		rules := make([]Rule, limit+1)
		for i := range rules {
			rules[i] = uiRule()
			rules[i].ID = "r" + strings.Repeat("x", i)
		}
		if _, err := Compile(rules[:limit], src); err != nil {
			t.Errorf("%s: %d rules rejected: %v", src, limit, err)
		}
		if _, err := Compile(rules, src); err == nil {
			t.Errorf("%s: %d rules accepted, want at most %d", src, limit+1, limit)
		}
	}
	if n := len(catalog) + MaxRepositoryRules + MaxOperatorRules; n > MaxRequirements {
		t.Errorf("built-in %d + repository %d + operator %d = %d requirements, over the %d the review can account for",
			len(catalog), MaxRepositoryRules, MaxOperatorRules, n, MaxRequirements)
	}
}

func idsWith(t *testing.T, files []string, custom []Custom) []string {
	t.Helper()
	reqs, err := ForFilesWith(context.Background(), files, custom)
	if err != nil {
		t.Fatal(err)
	}
	return IDs(reqs)
}

func TestCustomRulesAddToBuiltInsAndNeverRemoveThem(t *testing.T) {
	custom, err := Compile([]Rule{uiRule()}, SourceRepository)
	if err != nil {
		t.Fatal(err)
	}
	files := []string{"apps/console/src/page.tsx", "go/internal/queue/claim.go"}
	got := idsWith(t, files, custom)
	builtIn := IDs(ForFiles(files))
	for _, id := range builtIn {
		if !slices.Contains(got, id) {
			t.Errorf("requirements = %v, lost built-in %q", got, id)
		}
	}
	if !slices.Contains(got, "console-e2e") {
		t.Errorf("requirements = %v, want the matching custom rule", got)
	}
	if got := idsWith(t, []string{"go/cmd/main.go"}, custom); slices.Contains(got, "console-e2e") {
		t.Errorf("requirements = %v, a rule whose paths do not match must not apply", got)
	}
}

func TestCustomRulesCanMatchDocumentation(t *testing.T) {
	r := uiRule()
	r.ID, r.Paths = "adr-review", []string{"docs/adr/*.md"}
	custom, err := Compile([]Rule{r}, SourceOperator)
	if err != nil {
		t.Fatal(err)
	}
	if got := idsWith(t, []string{"docs/adr/0001.md"}, custom); !slices.Equal(got, []string{"adr-review"}) {
		t.Errorf("requirements = %v, want the docs rule even though docs owe no built-in proof", got)
	}
}

func TestMergeLetsOperatorRulesReplaceSameIDRepositoryRules(t *testing.T) {
	repoRule, opRule, other := uiRule(), uiRule(), uiRule()
	opRule.Why = "operator wording"
	other.ID = "formal-model"
	repo, err := Compile([]Rule{repoRule, other}, SourceRepository)
	if err != nil {
		t.Fatal(err)
	}
	op, err := Compile([]Rule{opRule}, SourceOperator)
	if err != nil {
		t.Fatal(err)
	}
	merged, replaced := Merge(repo, op)
	if !slices.Equal(replaced, []string{"console-e2e"}) {
		t.Errorf("replaced = %v, want console-e2e", replaced)
	}
	var ids []string
	for _, c := range merged {
		ids = append(ids, c.ID)
		if c.ID == "console-e2e" && (c.Source != SourceOperator || c.Why != "operator wording") {
			t.Errorf("console-e2e = %+v, want the operator's rule", c.Requirement)
		}
	}
	if !slices.Equal(ids, []string{"formal-model", "console-e2e"}) {
		t.Errorf("merged ids = %v", ids)
	}
}
