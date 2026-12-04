package review

import (
	"context"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/engine"
)

// TestEveryReadLimitAllowsTheRuleFilesCopiedToTheRoot ties the prompt to
// skillPaths: those are copied beside repo/ and packet/, so a limit naming only
// those two would forbid reading the rules the engine is told to trust.
func TestEveryReadLimitAllowsTheRuleFilesCopiedToTheRoot(t *testing.T) {
	for _, tc := range []struct {
		engine    string
		runChecks bool
		limits    int
	}{
		{"muse", false, 1},
		{"muse", true, 1},
		{"opencode", true, 2},
	} {
		eng := &recordingEngine{out: report("")}
		r, _, _ := setup(t, eng)
		r.RunChecks = tc.runChecks
		r.Engines = func(string) (engine.Engine, error) { return eng, nil }
		j := job
		j.Engine = tc.engine
		if _, err := r.Review(context.Background(), j); err != nil {
			t.Fatal(err)
		}
		var limits []string
		for _, para := range strings.Split(strings.ReplaceAll(eng.req.Prompt, "\n- ", "\n\n- "), "\n\n") {
			text := strings.Join(strings.Fields(para), " ")
			if i := strings.Index(strings.ToLower(text), "read outside"); i >= 0 {
				limits = append(limits, text[i:])
			}
		}
		if len(limits) != tc.limits {
			t.Fatalf("%s run=%v: %d read limits, want %d: %q", tc.engine, tc.runChecks, len(limits), tc.limits, limits)
		}
		for _, limit := range limits {
			for _, p := range skillPaths {
				if !strings.Contains(limit, "`"+p+"`") && !strings.Contains(limit, "`"+p+"/`") {
					t.Errorf("%s run=%v: the read limit does not allow %s: %q", tc.engine, tc.runChecks, p, limit)
				}
			}
		}
	}
}
