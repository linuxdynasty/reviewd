package poster

import (
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

func TestMissingProofWithholdsTheThumbsUpAndIsNamedInTheBody(t *testing.T) {
	c := &fakeClient{}
	chk := findings.Checked{MissingProof: []string{"contention: required proof is skipped"}}
	post(t, c, report(), chk)
	if c.reactions != 0 {
		t.Errorf("reactions = %d, want no thumbs-up while required proof is missing", c.reactions)
	}
	body := c.reviews[0].Body
	if !strings.Contains(body, "contention: required proof is skipped") {
		t.Errorf("body does not name the missing proof:\n%s", body)
	}
	if !strings.Contains(body, "not an all-clear") {
		t.Errorf("body does not warn that the review is not an all-clear:\n%s", body)
	}
}

func TestNoMissingProofKeepsTheThumbsUp(t *testing.T) {
	c := &fakeClient{}
	post(t, c, report(), findings.Checked{})
	if c.reactions != 1 {
		t.Errorf("reactions = %d, want the thumbs-up for a clean review", c.reactions)
	}
}
