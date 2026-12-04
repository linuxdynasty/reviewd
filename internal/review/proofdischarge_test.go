package review

import (
	"context"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/github"
)

// proofReport is a clean report whose proof rows satisfy ids with evidence.
func proofReport(ids ...string) []byte {
	rows := make([]string, len(ids))
	for i, id := range ids {
		rows[i] = `{"requirement":"` + id + `","status":"satisfied","evidence":"ci check e2e: success"}`
	}
	return []byte(`{"verdict":"Reviewed.","proof_tier":"unit","summary":["ok"],"not_checked":[],"findings":[],"proof":[` +
		strings.Join(rows, ",") + `]}`)
}

func TestUIRuntimeAndCustomProofAreDischargedByEvidencedRows(t *testing.T) {
	for name, tc := range map[string]struct {
		satisfied   []string
		wantMissing []string
		wantClear   []string
	}{
		"all accounted for": {
			satisfied: []string{"focused-tests", "ui-runtime", "repo-formal-model"},
			wantClear: []string{"ui-runtime", "repo-formal-model"},
		},
		"custom and ui rows omitted": {
			satisfied:   []string{"focused-tests"},
			wantMissing: []string{"ui-runtime", "repo-formal-model"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, gh, _ := proofSetup(t)
			gh.files = []github.File{{Filename: "web/src/App.tsx", Status: "modified"}, {Filename: "a.go", Status: "modified"}}
			r.Engines = func(string) (engine.Engine, error) { return &recordingEngine{out: proofReport(tc.satisfied...)}, nil }
			res, err := r.Review(context.Background(), lastAttempt())
			if err != nil {
				t.Fatal(err)
			}
			body := gh.reviews[0].Body
			if res.MissingProof != len(tc.wantMissing) {
				t.Errorf("missing proof = %d, want %d:\n%s", res.MissingProof, len(tc.wantMissing), body)
			}
			for _, id := range tc.wantMissing {
				if !strings.Contains(body, id) {
					t.Errorf("review does not name missing %s:\n%s", id, body)
				}
			}
			for _, id := range tc.wantClear {
				if strings.Contains(body, id+":") {
					t.Errorf("review holds %s as missing although it was satisfied:\n%s", id, body)
				}
			}
		})
	}
}

func TestARejectedProofConfigNoteStaysOnOneLine(t *testing.T) {
	r, gh, ws := proofSetup(t)
	// An unknown key makes the decoder quote the offending lines.
	ws.base[".reviewd.toml"] = repoRule + "disable = [\n  \"focused-tests\",\n]\n"
	if _, err := r.Review(context.Background(), lastAttempt()); err != nil {
		t.Fatal(err)
	}
	// The decoder names the offending key after a line break; the note must
	// carry it on the same line as the rest of the note.
	found := false
	for _, line := range strings.Split(gh.reviews[0].Body, "\n") {
		if strings.Contains(line, "was not applied") {
			found = true
			if !strings.Contains(line, "disable") {
				t.Errorf("the rejection note was split across lines; its line lacks the key: %q", line)
			}
		}
	}
	if !found {
		t.Errorf("no rejection note in the review:\n%s", gh.reviews[0].Body)
	}
}
