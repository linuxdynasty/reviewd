package review

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/workspace"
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
			r.RunChecks, r.CheckProcs, r.Timeout = tc.runChecks, func() int { return 3 }, 40*time.Minute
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

func TestCheckProcsIsSampledDynamicallyPerReview(t *testing.T) {
	eng := &recordingEngine{out: report("")}
	r, _, _ := setup(t, eng)
	r.RunChecks = true
	current := 8
	r.CheckProcs = func() int { return current }

	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if eng.req.MaxProcs != 8 {
		t.Errorf("first review MaxProcs = %d, want 8", eng.req.MaxProcs)
	}

	current = 4
	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if eng.req.MaxProcs != 4 {
		t.Errorf("second review MaxProcs = %d, want 4", eng.req.MaxProcs)
	}

	current = -2
	if _, err := r.Review(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if eng.req.MaxProcs != 0 {
		t.Errorf("negative CheckProcs yielded MaxProcs = %d, want 0", eng.req.MaxProcs)
	}
}

func TestGoCacheIsPreparedOnlyWhenChecksRunAndWarmsOnlyTrustedBases(t *testing.T) {
	canned := workspace.GoCache{ModCache: "/cache/gomod-1234", BuildCache: "/work/scratch/gocache"}
	for _, tc := range []struct {
		name      string
		runChecks bool
		fork      bool
		branch    string // default branch (PR base is always "main")
		wantCall  bool
		wantWarm  bool
	}{
		{"trusted base with checks", true, false, "main", true, true},
		{"untrusted base with checks", true, false, "trunk", true, false},
		{"fork with checks", true, true, "main", false, false},
		{"checks disabled", false, false, "main", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng := &recordingEngine{out: report("")}
			r, gh, ws := setup(t, eng)
			ws.goCache = canned
			r.RunChecks = tc.runChecks
			gh.fork = tc.fork
			gh.branch = tc.branch

			if _, err := r.Review(context.Background(), job); err != nil {
				t.Fatal(err)
			}
			if !tc.wantCall {
				if len(ws.goCacheCalls) != 0 {
					t.Errorf("PrepareGoCache called %v, want zero calls", ws.goCacheCalls)
				}
				if eng.req.GoModCache != "" || eng.req.GoCache != "" {
					t.Errorf("engine received Go caches (%q, %q), want empty", eng.req.GoModCache, eng.req.GoCache)
				}
				return
			}
			if len(ws.goCacheCalls) != 1 {
				t.Fatalf("PrepareGoCache calls = %v, want 1", ws.goCacheCalls)
			}
			if got := ws.goCacheCalls[0]; got.baseSHA != baseSHA || got.allowWarm != tc.wantWarm {
				t.Errorf("PrepareGoCache call = %+v, want baseSHA=%q allowWarm=%v", got, baseSHA, tc.wantWarm)
			}
			if eng.req.GoModCache != canned.ModCache || eng.req.GoCache != canned.BuildCache {
				t.Errorf("engine request caches = (%q, %q), want (%q, %q)", eng.req.GoModCache, eng.req.GoCache, canned.ModCache, canned.BuildCache)
			}
		})
	}
}
