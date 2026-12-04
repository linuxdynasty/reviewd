package review

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// An operator must be able to see that a rule was required because it could
// not be matched, not because a changed file matched it.
func TestReviewWarnsWhenRuleMatchingReachesItsLimit(t *testing.T) {
	r, gh, _ := proofSetup(t)
	gh.files = append(gh.files, github.File{Filename: strings.Repeat("d/", 1<<22) + "x.bin"})
	var buf bytes.Buffer
	r.Log = slog.New(slog.NewTextHandler(&buf, nil))
	j := lastAttempt()
	j.ProofRules = []proofreq.Rule{{ID: "deep-proof", Tier: "unit", Why: "Deep suite ran.", Paths: []string{strings.Repeat("a/", 127) + "b"}}}

	if _, err := r.Review(context.Background(), j); err != nil {
		t.Fatalf("Review() error = %v", err)
	}
	if !strings.Contains(buf.String(), "reached its work limit") || !strings.Contains(buf.String(), "assumed=deep-proof") {
		t.Errorf("no warning naming the assumed rule:\n%.2000s", buf.String())
	}
}
