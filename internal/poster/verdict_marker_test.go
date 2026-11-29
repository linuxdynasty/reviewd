package poster

import (
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

func TestPostAppendsVerdictMarkerAndReportsBlocking(t *testing.T) {
	t.Run("clean review", func(t *testing.T) {
		c := &fakeClient{}
		res := post(t, c, report(), findings.Checked{Inline: []findings.Finding{finding("P2", "Minor")}})
		if res.Blocking {
			t.Errorf("Blocking = true, want false for P2-only review")
		}
		want := "<!-- reviewd:verdict=clean p0=0 p1=0 p2=1 p3=0 missing_proof=0 rejected_blocking=0 -->"
		if !strings.Contains(c.reviews[0].Body, want) {
			t.Errorf("body missing %q:\n%s", want, c.reviews[0].Body)
		}
		if !strings.Contains(c.reviews[0].Body, Marker(pr.HeadSHA)) {
			t.Errorf("body missing head marker %q", Marker(pr.HeadSHA))
		}
	})

	t.Run("blocking P1 and missing proof", func(t *testing.T) {
		c := &fakeClient{}
		res := post(t, c, report(), findings.Checked{
			BodyOnly:     []findings.Finding{finding("P1", "Missing live proof")},
			MissingProof: []string{"live-postgres"},
		})
		if !res.Blocking || res.MissingProof != 1 || res.Counts.P1 != 1 {
			t.Errorf("result = %+v, want Blocking=true MissingProof=1 P1=1", res)
		}
		want := "<!-- reviewd:verdict=blocking p0=0 p1=1 p2=0 p3=0 missing_proof=1 rejected_blocking=0 -->"
		if !strings.Contains(c.reviews[0].Body, want) {
			t.Errorf("body missing %q:\n%s", want, c.reviews[0].Body)
		}
	})
}
