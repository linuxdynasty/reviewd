package proofreq

import (
	"slices"
	"testing"
)

func TestCIVerified(t *testing.T) {
	ok := Check{Name: "go-race (1)", Status: "completed", Conclusion: "success"}
	for name, tc := range map[string]struct {
		checks []Check
		want   []string
	}{
		"green":                  {[]Check{ok}, []string{"go-race (1)"}},
		"skipped sibling":        {[]Check{ok, {"race docs", "completed", "skipped"}, {"race x", "completed", "neutral"}}, []string{"go-race (1)"}},
		"unrelated red":          {[]Check{ok, {"gosec", "completed", "failure"}}, []string{"go-race (1)"}},
		"no matching check":      {[]Check{{"lint", "completed", "success"}}, nil},
		"only skipped":           {[]Check{{"go-race", "completed", "skipped"}}, nil},
		"one red":                {[]Check{ok, {"race-graph", "completed", "failure"}}, nil},
		"one cancelled":          {[]Check{ok, {"race-graph", "completed", "cancelled"}}, nil},
		"one pending":            {[]Check{ok, {"race-graph", "in_progress", ""}}, nil},
		"queued with conclusion": {[]Check{{"go-race", "queued", "success"}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got := CIVerified([]Requirement{{ID: "race", CheckPatterns: []string{"race"}}}, tc.checks)
			if !slices.Equal(got["race"], tc.want) {
				t.Errorf("CIVerified = %v, want %v", got["race"], tc.want)
			}
		})
	}
}

func TestCIVerifiedNeedsCheckPatterns(t *testing.T) {
	got := CIVerified([]Requirement{{ID: "flow-diagram"}}, []Check{{"flow-diagram", "completed", "success"}})
	if len(got) != 0 {
		t.Errorf("a requirement with no check patterns was verified by name: %v", got)
	}
}

func TestCIVerifiedCountsOnlyWholeWordMatches(t *testing.T) {
	for name, tc := range map[string]struct {
		check, pattern string
		want           bool
	}{
		"inside a word":     {"Scorecard analysis", "core", false},
		"end of a word":     {"Deploy latest", "test", false},
		"live in deliver":   {"Deliver preview", "live", false},
		"race in trace":     {"upload trace", "race", false},
		"word":              {"go-core", "core", true},
		"plural":            {"End-to-end Tests", "test", true},
		"bench plural":      {"Benchmarks", "benchmark", true},
		"several words":     {"ci / console-e2e (chromium)", "console-e2e", true},
		"words out of turn": {"e2e console", "console-e2e", false},
		"inside first word": {"webconsole-e2e", "console-e2e", false},
		"punctuation only":  {"go-race", "-", false},
	} {
		t.Run(name, func(t *testing.T) {
			got := CIVerified([]Requirement{{ID: "x", CheckPatterns: []string{tc.pattern}}},
				[]Check{{tc.check, "completed", "success"}})
			if (len(got["x"]) > 0) != tc.want {
				t.Errorf("check %q, pattern %q: verified = %v, want %v", tc.check, tc.pattern, got["x"], tc.want)
			}
		})
	}
}

// A red check vetoes on the loose substring match, while credit needs whole
// words.
func TestCIVerifiedVetoesOnALooseMatch(t *testing.T) {
	got := CIVerified([]Requirement{{ID: "race", CheckPatterns: []string{"race"}}},
		[]Check{{"go-race", "completed", "success"}, {"racedetector", "completed", "failure"}})
	if len(got) != 0 {
		t.Errorf("verified despite a failed matching check: %v", got)
	}
}

// A "Benchmarks" workflow is the usual home of the scaled measurement.
func TestCIVerifiedCreditsABenchmarksCheckForScaledPerf(t *testing.T) {
	req, ok := ByID("scaled-perf")
	if !ok {
		t.Fatal("no scaled-perf requirement")
	}
	got := CIVerified([]Requirement{req}, []Check{{"Benchmarks", "completed", "success"}})
	if len(got["scaled-perf"]) != 1 {
		t.Errorf("CIVerified = %v, want the Benchmarks check", got)
	}
}
