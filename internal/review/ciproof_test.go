package review

import (
	"context"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/poller"
)

// skippedReport is a clean report whose engine could not run the focused tests.
const skippedReport = `{"verdict":"Reviewed.","proof_tier":"unit","summary":["ok"],"not_checked":[],"findings":[],` +
	`"proof":[{"requirement":"focused-tests","status":"skipped","evidence":"no network"}]}`

func TestGreenCIDischargesProofTheEngineCouldNotRun(t *testing.T) {
	green := github.CheckRun{Name: "go-core", Status: "completed", Conclusion: "success"}
	for name, tc := range map[string]struct {
		checks  []github.CheckRun
		fork    bool
		edits   github.File
		report  string
		missing int
	}{
		"green":       {checks: []github.CheckRun{green}, report: skippedReport},
		"row omitted": {checks: []github.CheckRun{green}, report: string(proofReport())},
		"red":         {checks: []github.CheckRun{green, {Name: "unit-db", Status: "completed", Conclusion: "failure"}}, report: skippedReport, missing: 1},
		"pending":     {checks: []github.CheckRun{{Name: "go-core", Status: "in_progress"}}, report: skippedReport, missing: 1},
		"no check":    {report: skippedReport, missing: 1},
		// A workflow change also owes flow-diagram, which no check can settle.
		"edits its workflow":    {checks: []github.CheckRun{green}, edits: github.File{Filename: ".github/workflows/ci.yml"}, report: skippedReport, missing: 2},
		"edits an action":       {checks: []github.CheckRun{green}, edits: github.File{Filename: ".github/actions/test/action.yml"}, report: skippedReport, missing: 1},
		"moves a workflow away": {checks: []github.CheckRun{green}, edits: github.File{Filename: "ci/old.yml", PreviousFilename: ".github/workflows/ci.yml"}, report: skippedReport, missing: 2},
		"fork":                  {checks: []github.CheckRun{green}, fork: true, report: skippedReport, missing: 1},
	} {
		t.Run(name, func(t *testing.T) {
			r, gh, _ := setup(t, &recordingEngine{out: []byte(tc.report)})
			gh.files = []github.File{{Filename: "a.go", Status: "modified"}}
			if tc.edits.Filename != "" {
				gh.files = append(gh.files, tc.edits)
			}
			gh.checks = tc.checks
			gh.fork = tc.fork
			res, err := r.Review(context.Background(), lastAttempt())
			if err != nil {
				t.Fatal(err)
			}
			body := gh.reviews[0].Body
			if res.MissingProof != tc.missing || res.Blocking != (tc.missing > 0) {
				t.Errorf("missing proof = %d blocking = %v, want %d:\n%s", res.MissingProof, res.Blocking, tc.missing, body)
			}
			if got := strings.Contains(body, "accepted from passing CI"); got != (tc.missing == 0) {
				t.Errorf("CI acceptance note present = %v:\n%s", got, body)
			}
		})
	}
}

func TestProofFileTellsTheEngineWhatCIAlreadyProved(t *testing.T) {
	r, gh, ws := proofSetup(t)
	gh.files = []github.File{{Filename: "a.go", Status: "modified"}}
	gh.checks = []github.CheckRun{{Name: "go-core", Status: "completed", Conclusion: "success"}}
	r.Engines = func(string) (engine.Engine, error) { return &recordingEngine{out: []byte(skippedReport)}, nil }
	if _, err := r.Review(context.Background(), lastAttempt()); err != nil {
		t.Fatal(err)
	}
	proof := proofFile(t, ws)
	if !strings.Contains(proof, "Proved by CI") {
		t.Errorf("proof.md does not say CI proved focused-tests:\n%s", proof)
	}
}

func TestARepairedReportIsNotHeldToProofCIAlreadyGave(t *testing.T) {
	// The first report omits every row; the repair answers only the one CI
	// did not settle.
	eng := &repairingEngine{
		recordingEngine: recordingEngine{out: proofReport()},
		repairOut:       proofReport("ui-runtime"),
	}
	r, gh, _ := setup(t, &eng.recordingEngine)
	r.Engines = func(string) (engine.Engine, error) { return eng, nil }
	gh.files = []github.File{{Filename: "web/src/App.tsx", Status: "modified"}, {Filename: "a.go", Status: "modified"}}
	gh.checks = []github.CheckRun{{Name: "go-core", Status: "completed", Conclusion: "success"}}
	res, err := r.Review(context.Background(), poller.Job{Repo: "o/r", Engine: "muse", PR: github.PullRequest{Number: 7, HeadSHA: gh.headSHA}})
	if err != nil {
		t.Fatal(err)
	}
	if eng.repairCalls != 1 || res.MissingProof != 0 {
		t.Errorf("repair calls = %d, missing proof = %d, want 1 and 0:\n%s", eng.repairCalls, res.MissingProof, gh.reviews[0].Body)
	}
}
