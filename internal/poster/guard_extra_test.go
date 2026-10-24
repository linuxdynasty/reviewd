package poster

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

const guardTok = "ghp_Qr5tUv8xYz1AbCdEfGhIjKlMnOpQrStUvWx"

func TestATokenSplitAcrossTwoFieldsIsRefused(t *testing.T) {
	half := len(guardTok) / 2
	rep := report()
	rep.NotChecked = []string{"first half " + guardTok[:half], guardTok[half:] + " second half"}
	c := &fakeClient{}
	_, err := PostGuarded(context.Background(), c, "o/r", pr, rep, findings.Checked{}, []string{guardTok})
	if !errors.Is(err, ErrSecretInOutput) {
		t.Fatalf("PostGuarded() error = %v, want ErrSecretInOutput: two bullets next to each other post as one string", err)
	}
	if len(c.reviews) != 0 {
		t.Error("a review was posted")
	}
}

func TestBase64OfATokenBehindAnyPrefixOrSuffixIsRefused(t *testing.T) {
	for _, prefix := range []string{"", "a", "ab", "abc", "Bearer ", "GITHUB_TOKEN=", "Authorization: token ", "x-access-token:"} {
		for _, suffix := range []string{"", "!", "\n", "\r\n"} {
			payload := prefix + guardTok + suffix
			for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
				f := finding("P1", "leak")
				f.Fix = "dump " + enc.EncodeToString([]byte(payload))
				c := &fakeClient{}
				_, err := PostGuarded(context.Background(), c, "o/r", pr, report(), findings.Checked{Inline: []findings.Finding{f}}, []string{guardTok})
				if !errors.Is(err, ErrSecretInOutput) {
					t.Errorf("base64 of %q was posted", payload)
				}
			}
		}
	}
}

func TestAnHonestReviewIsPostedWhileASecretIsConfigured(t *testing.T) {
	f := finding("P1", "weak assertion")
	f.Verification = "Read internal/poster/guard.go, then ran go test ./... which exited 0 in 4.2s; no token appears here."
	f.Fix = "Assert on the returned value and its error."
	rep := report()
	rep.Summary = []string{"Checked the callers with rg and read each one.", strings.Repeat("A long ordinary sentence about a function name and a file path. ", 20)}
	c := &fakeClient{}
	if _, err := PostGuarded(context.Background(), c, "o/r", pr, rep, findings.Checked{Inline: []findings.Finding{f}}, []string{guardTok}); err != nil {
		t.Fatalf("an ordinary review was refused: %v", err)
	}
	if len(c.reviews) != 1 {
		t.Errorf("posted %d reviews, want 1", len(c.reviews))
	}
}
