package review

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// floodReport is an engine report with more could-not-do entries than a review
// body lists.
func floodReport(t *testing.T) []byte {
	t.Helper()
	entries := make([]string, 40)
	for i := range entries {
		entries[i] = fmt.Sprintf("engine-entry-%02d", i)
	}
	list, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(`{"verdict":"Reviewed.","proof_tier":"unit","summary":["scope clean"],"not_checked":` + string(list) + `,"findings":[]}`)
}

func TestTheEngineCannotPushReviewdsOwnNotesOutOfTheReview(t *testing.T) {
	r, gh, ws := proofSetup(t)
	ws.base[proofreq.RepoFile] = "[[proof_rules]\n"
	gh.diff = strings.Repeat("+x\n", 2<<20) // over the packet's diff cap
	flood := &recordingEngine{out: floodReport(t)}
	r.Engines = func(string) (engine.Engine, error) { return flood, nil }
	if _, err := r.Review(context.Background(), lastAttempt()); err != nil {
		t.Fatal(err)
	}
	body := gh.reviews[0].Body
	for _, want := range []string{
		proofreq.RepoFile + " was not applied",
		"Part of the diff was not shown",
		"engine-entry-00",
		"more not shown",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the review body lacks %q:\n%s", want, body)
		}
	}
}
