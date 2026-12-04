package review

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/engine"
)

func TestCheckMaxProcsSharesTheProcessorsBetweenReviews(t *testing.T) {
	for _, tc := range []struct{ cpus, reviews, want int }{
		{12, 4, 3},
		{12, 1, 12},
		{12, 5, 2},
		{12, 16, 2},
		{1, 1, 2},
		{12, 0, 12},
		{12, -1, 12},
	} {
		if got := CheckMaxProcs(tc.cpus, tc.reviews); got != tc.want {
			t.Errorf("CheckMaxProcs(%d, %d) = %d, want %d", tc.cpus, tc.reviews, got, tc.want)
		}
	}
}

func TestTheEngineIsToldTheConfiguredTimeoutAndCappedOnlyWhenChecksRun(t *testing.T) {
	for _, tc := range []struct {
		name      string
		runChecks bool
		fork      bool
		wantProcs int
	}{
		{"checks run", true, false, 3},
		{"checks off", false, false, 0},
		{"fork", true, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng := &recordingEngine{out: report("")}
			r, gh, _ := setup(t, eng)
			gh.fork = tc.fork
			r.RunChecks, r.CheckProcs, r.Timeout = tc.runChecks, 3, 40*time.Minute
			if _, err := r.Review(context.Background(), job); err != nil {
				t.Fatal(err)
			}
			if eng.req.MaxProcs != tc.wantProcs {
				t.Errorf("MaxProcs = %d, want %d", eng.req.MaxProcs, tc.wantProcs)
			}
			if !strings.Contains(eng.req.Prompt, "40 minutes") {
				t.Error("the prompt does not state the reviewer's 40 minute timeout")
			}
		})
	}
}

func TestThePromptDescribesTheShellOfTheJobsEngine(t *testing.T) {
	for name, sandboxed := range map[string]bool{"muse": true, "opencode": false} {
		eng := &recordingEngine{out: report("")}
		r, _, _ := setup(t, eng)
		r.RunChecks = true
		r.Engines = func(string) (engine.Engine, error) { return eng, nil }
		j := job
		j.Engine = name
		if _, err := r.Review(context.Background(), j); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(eng.req.Prompt, "The shell is sandboxed"); got != sandboxed {
			t.Errorf("%s: prompt says the shell is sandboxed = %v, want %v", name, got, sandboxed)
		}
	}
}
