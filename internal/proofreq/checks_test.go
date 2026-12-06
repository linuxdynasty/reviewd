package proofreq

import "testing"

func TestMatchesPattern(t *testing.T) {
	cases := []struct {
		name      string
		checkName string
		patterns  []string
		want      bool
	}{
		{"case insensitive substring", "CI / Go-Race-Complete", []string{"race"}, true},
		{"uppercase pattern matches lowercase check", "go-test", []string{"TEST"}, true},
		{"skips empty patterns", "deploy-preview", []string{"", "race"}, false},
		{"only empty patterns never match", "anything", []string{""}, false},
		{"nil patterns never match", "anything", nil, false},
		{"non-matching substring", "cloudflare pages", []string{"test", "core", "unit"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MatchesPattern(tc.checkName, tc.patterns); got != tc.want {
				t.Errorf("MatchesPattern(%q, %v) = %v, want %v", tc.checkName, tc.patterns, got, tc.want)
			}
		})
	}
}

func TestMatchesCheck(t *testing.T) {
	ui, ok := ByID("ui-runtime")
	if !ok {
		t.Fatal("missing built-in ui-runtime requirement")
	}
	perf, ok := ByID("scaled-perf")
	if !ok {
		t.Fatal("missing built-in scaled-perf requirement")
	}
	flow, ok := ByID("flow-diagram")
	if !ok {
		t.Fatal("missing built-in flow-diagram requirement")
	}
	custom := Requirement{
		ID:            "custom-state",
		CheckPatterns: []string{"model-check"},
		Artifacts:     []string{"statechart"},
	}

	cases := []struct {
		name      string
		req       Requirement
		checkName string
		want      bool
	}{
		{"matches check pattern", ui, "web / Playwright-E2E", true},
		{"matches artifact keyword screenshot", ui, "upload-Screenshots", true},
		{"matches artifact keyword measurement", perf, "run-benchmark", true},
		{"unrelated check does not match ui", ui, "deploy-preview", false},
		{"flow-diagram matches nothing", flow, "diagram-test-race", false},
		{"custom matches check pattern", custom, "ci / Model-Check", true},
		{"custom matches artifact keyword", custom, "verify-xstate", true},
		{"custom ignores unrelated check", custom, "lint", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MatchesCheck(tc.req, tc.checkName); got != tc.want {
				t.Errorf("MatchesCheck(%q, %q) = %v, want %v", tc.req.ID, tc.checkName, got, tc.want)
			}
		})
	}
}

func TestMatchesAnyCheck(t *testing.T) {
	reqs := ForFiles([]string{"internal/poller/poller.go"})
	if !MatchesAnyCheck(reqs, "go-test") {
		t.Error("MatchesAnyCheck(poller, go-test) = false, want true")
	}
	if !MatchesAnyCheck(reqs, "go-RACE-complete") {
		t.Error("MatchesAnyCheck(poller, go-RACE-complete) = false, want true")
	}
	if MatchesAnyCheck(reqs, "deploy-preview") {
		t.Error("MatchesAnyCheck(poller, deploy-preview) = true, want false")
	}
	if MatchesAnyCheck(nil, "go-test") {
		t.Error("MatchesAnyCheck(nil, go-test) = true, want false")
	}
}
