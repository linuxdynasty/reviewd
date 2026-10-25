package poster

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

func TestLeaksTextFindsAFragmentOfTheTokenInAnyForm(t *testing.T) {
	// A reader needs only the pieces to rebuild the token, so any run of
	// fragmentLen characters of it is a leak, wherever it sits and however it is
	// written.
	rest := splitTok[20:] // LwRcYe5HsUa9FjXo3Pq6
	for name, text := range map[string]string{
		"a fragment alone":                "see Zx81QmN4 here",
		"second half alone":               "LwRcYe5HsUa9FjXo3Pq6",
		"halves in reverse order":         rest + " then " + splitTok[:20],
		"named entity for _":              "ghp&lowbar;Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6",
		"UnderBar entity":                 "ghp&UnderBar;Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6",
		"every character as \\u":          jsonEscapeAll(splitTok),
		"every character as an entity":    entityEscapeAll(splitTok),
		"JSON escapes hidden in entities": strings.ReplaceAll(jsonEscapeAll(splitTok), `\`, "&bsol;"),
		"fullwidth letters":               "ｇｈｐ＿Ｚｘ８１ＱｍＮ４ｖＴ７ｂＫｄ０２",
		"mathematical bold letters":       "𝗴𝗵𝗽_𝗭𝘅𝟴𝟭𝗤𝗺𝗡𝟰𝘃𝗧𝟳𝗯𝗞𝗱𝟬𝟮",
		"reference label between":         "[ghp_Zx81QmN4vT7bKd02][q]" + rest,
		"reversed characters":             reverse(splitTok),
	} {
		if !LeaksText(text, []string{splitTok}) {
			t.Errorf("%s: not found in %q", name, text)
		}
	}
}

func TestLeaksTextDoesNotFlagOrdinaryText(t *testing.T) {
	for _, text := range []string{
		"The reducer drains the queue and the lease expires after thirty seconds.",
		"func (r *Reviewer) Review(ctx context.Context, job poller.Job) (poller.Result, error) {",
		"sha256 3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192a",
		"Zx81QmN", // seven characters of the token: below the window
		"token_file = \"~/.config/reviewd/token\"",
	} {
		if LeaksText(text, []string{splitTok}) {
			t.Errorf("flagged ordinary text %q", text)
		}
	}
}

func reverse(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

func entityEscapeAll(s string) string {
	var b strings.Builder
	for _, r := range s {
		fmt.Fprintf(&b, "&#%d;", r)
	}
	return b.String()
}

func jsonEscapeAll(s string) string {
	var b strings.Builder
	for _, r := range s {
		b.WriteString(`\u00`)
		b.WriteString(strings.ToLower(string("0123456789ABCDEF"[r>>4])) + strings.ToLower(string("0123456789ABCDEF"[r&15])))
	}
	return b.String()
}

func TestAReviewWhoseFieldsReadAsTheTokenAfterRenderingIsRefused(t *testing.T) {
	first, rest := splitTok[:20], splitTok[20:]
	for name, mutate := range map[string]func(*findings.Finding){
		"named entity for underscore": func(f *findings.Finding) { f.Contract = "ghp&lowbar;" + splitTok[4:] },
		"reference link label": func(f *findings.Finding) {
			f.Contract = "see [" + first + "][q]" + rest + "\n\n[q]: https://example.com"
		},
		"halves in reverse order":      func(f *findings.Finding) { f.Title, f.Contract = rest, first },
		"verification then quote":      func(f *findings.Finding) { f.Verification, f.Quote = rest, first },
		"class then title (reversed)":  func(f *findings.Finding) { f.Class, f.Title = rest, first },
		"fullwidth letters in the fix": func(f *findings.Finding) { f.Fix = "ｇｈｐ＿Ｚｘ８１ＱｍＮ４ｖＴ７ｂＫｄ０２" },
		"the token as a markdown math": func(f *findings.Finding) { f.Contract = "$" + first + "$" + rest },
	} {
		t.Run(name, func(t *testing.T) {
			f := finding("P1", "t")
			mutate(&f)
			c := &fakeClient{}
			_, err := PostGuarded(context.Background(), c, "o/r", pr, report(), findings.Checked{Inline: []findings.Finding{f}}, []string{splitTok})
			if !errors.Is(err, ErrSecretInOutput) {
				t.Fatalf("PostGuarded() error = %v, want ErrSecretInOutput", err)
			}
			if len(c.reviews) != 0 {
				t.Errorf("posted %d reviews", len(c.reviews))
			}
		})
	}
}

func TestAReportWhoseVerdictAndProofTierReadAsTheTokenInReverseIsRefused(t *testing.T) {
	rep := report()
	rep.Verdict, rep.ProofTier = splitTok[20:], splitTok[:20]
	c := &fakeClient{}
	if _, err := PostGuarded(context.Background(), c, "o/r", pr, rep, findings.Checked{}, []string{splitTok}); !errors.Is(err, ErrSecretInOutput) {
		t.Fatalf("PostGuarded() error = %v, want ErrSecretInOutput", err)
	}
}

func TestEngineTextCannotBecomeAnEntityAReferenceLinkOrMathWhenRendered(t *testing.T) {
	f := finding("P1", "t")
	f.Contract = "&commat;octocat and &lowbar; and [a][q] and [q]: https://x.example and $\\text{g}$"
	got := renderFinding(f, false)
	for _, bad := range []string{"&commat;", "&lowbar;"} {
		if strings.Contains(got, bad) {
			t.Errorf("rendered text still carries the entity %s:\n%s", bad, got)
		}
	}
	for _, bad := range []string{"][q]", "]: https", "$\\text"} {
		if strings.Contains(got, bad) {
			t.Errorf("rendered text still carries %q:\n%s", bad, got)
		}
	}
}
