package poster

import (
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

// Proof that was not shown is reported, but it is not a code defect: it must not
// turn the review red, and it must not read as an all-clear either.
func TestMissingProofAloneDoesNotBlock(t *testing.T) {
	c := &fakeClient{}
	res := post(t, c, report(), findings.Checked{MissingProof: []string{"live-postgres: not run"}})

	if res.Blocking {
		t.Errorf("Blocking = true, want false: missing proof is not a code defect")
	}
	if res.MissingProof != 1 {
		t.Errorf("MissingProof = %d, want 1 still counted", res.MissingProof)
	}
	if c.reactions != 0 {
		t.Errorf("reactions = %d, want 0: a review with proof not shown is not an all-clear", c.reactions)
	}
	body := c.reviews[0].Body
	for _, want := range []string{
		"reviewd:verdict=clean p0=0 p1=0 p2=0 p3=0 missing_proof=1 rejected_blocking=0",
		"Required proof not shown (does not block, not an all-clear)",
		"live-postgres: not run",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}
}

// A real defect still blocks when proof is also missing.
func TestMissingProofDoesNotHideARealDefect(t *testing.T) {
	c := &fakeClient{}
	res := post(t, c, report(), findings.Checked{
		Inline:       []findings.Finding{finding("P1", "Real bug")},
		MissingProof: []string{"live-postgres: not run"},
	})
	if !res.Blocking || res.Counts.P1 != 1 || res.MissingProof != 1 {
		t.Errorf("result = %+v, want Blocking=true P1=1 MissingProof=1", res)
	}
}
