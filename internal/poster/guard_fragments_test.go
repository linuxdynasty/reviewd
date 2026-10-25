package poster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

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
	f.Contract = "&commat;octocat and &lowbar; and [a][q] and [q]: https://x.example and $\\text{g}$ and $$x$$"
	got := renderFinding(f, false)
	for _, bad := range []string{"&commat;", "&lowbar;"} {
		if strings.Contains(got, bad) {
			t.Errorf("rendered text still carries the entity %s:\n%s", bad, got)
		}
	}
	for _, bad := range []string{"][q]", "]: https"} {
		if strings.Contains(got, bad) {
			t.Errorf("rendered text still carries %q:\n%s", bad, got)
		}
	}
	if !strings.Contains(got, "&#36;") || strings.Contains(got, "&amp;#36;") {
		t.Errorf("a dollar sign should be the entity &#36;, not an escaped one:\n%s", got)
	}
	if strings.Contains(got, "$") {
		t.Errorf("rendered prose still carries a dollar sign, which GitHub reads as math:\n%s", got)
	}
}

func TestEngineTextCannotOpenACodeFenceThatGitHubRendersAsMathOrADiagram(t *testing.T) {
	// A fenced block labelled math needs no dollar sign at all, and GitHub renders
	// it as a formula whose text is the engine's, not the guard's.
	for name, text := range map[string]string{
		"math":               "```math\n\\mathrm{g}\n```",
		"math in a quote":    "> ```math\n> x\n> ```",
		"math in a list":     "- ```math\n  x\n  ```",
		"tilde fence":        "~~~math\nx\n~~~",
		"long fence":         "`````math\nx\n`````",
		"mermaid":            "```mermaid\ngraph TD\n```",
		"geojson":            "```geojson\n{}\n```",
		"suggestion":         "```suggestion\nx\n```",
		"indented":           "   ```math\nx\n   ```",
		"inline triple tick": "see ```math x``` here",
	} {
		f := finding("P1", "t")
		f.Contract = text
		got := renderFinding(f, false)
		// The only fence in the output is reviewd's own around the quote.
		if n := strings.Count(got, "```") + strings.Count(got, "~~~"); n != 2 {
			t.Errorf("%s: %d fence markers in the rendered finding, want only the 2 around the quote:\n%s", name, n, got)
		}
	}
}

const patTok = "github_pat_11AB7K2QD0wR5nTz8LmXc4_pV9yJ3hGfE6dSa1uBtNqWoZrIxCkMeHlYjOiUvTgP2bDFcAsXn"

func TestConstantTokenPrefixesAreNotAFragmentOfTheSecret(t *testing.T) {
	// A fragment is only as good as the randomness in it. The prefix every token
	// of a kind shares, and the fixed header git's credential form starts with, are
	// not secret and appear in ordinary text about tokens.
	for _, tok := range []string{patTok, "gho_Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6", "ghp_Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6"} {
		for name, text := range map[string]string{
			"the prefix named":      "starts with github_pat_ or ghp_ or gho_",
			"the redaction pattern": "`gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}`",
			"the basic-auth header": "Authorization: Basic eC1hY2Nlc3MtdG9rZW46",
			"hex of ghp_":           "67 68 70 5f",
			"hex of gho_":           "67 68 6f 5f",
			"the x-access-token":    "x-access-token:<token>",
			"prefix and two chars":  "see github_pat_11",
			"prefix and three":      "see github_pat_11A",
		} {
			if LeaksText(text, []string{tok}) {
				t.Errorf("%.12s…: flagged %s: %q", tok, name, text)
			}
		}
		// The random part is still found: four varying characters are enough.
		for i := 12; i+16 <= len(tok); i += 9 {
			if !LeaksText("see "+tok[i:i+16], []string{tok}) {
				t.Errorf("%.12s…: a 16-character piece at %d was not found", tok, i)
			}
		}
	}
}

func TestEveryEngineFieldIsCheckedBeforeAnythingIsPosted(t *testing.T) {
	// One case per place the engine's text can enter a post. A fragment is caught
	// by the rendered-text check too; the whole token is not, because the renderer
	// redacts a token-shaped string and would post the review, so only the check on
	// the fields as the engine wrote them refuses it.
	for name, frag := range map[string]string{"a fragment": "x" + splitTok[10:30] + "y", "the whole token": splitTok} {
		t.Run(name, func(t *testing.T) { everyEngineField(t, frag) })
	}
}

func everyEngineField(t *testing.T, frag string) {
	rejected := findings.Rejection{Finding: finding("P1", "t"), Reason: "line " + frag + " is not in the diff"}
	cases := map[string]func(*findings.Report, *findings.Checked){
		"verdict":      func(r *findings.Report, _ *findings.Checked) { r.Verdict = frag },
		"proof tier":   func(r *findings.Report, _ *findings.Checked) { r.ProofTier = frag },
		"summary":      func(r *findings.Report, _ *findings.Checked) { r.Summary = []string{"a", frag} },
		"not checked":  func(r *findings.Report, _ *findings.Checked) { r.NotChecked = []string{frag} },
		"inline file":  func(_ *findings.Report, c *findings.Checked) { c.Inline = []findings.Finding{withFile(frag + ".go")} },
		"inline quote": func(_ *findings.Report, c *findings.Checked) { c.Inline = []findings.Finding{withQuote(frag)} },
		"inline fix":   func(_ *findings.Report, c *findings.Checked) { c.Inline = []findings.Finding{withFix(frag)} },
		"inline contract": func(_ *findings.Report, c *findings.Checked) {
			f := finding("P1", "t")
			f.Contract = frag
			c.Inline = []findings.Finding{f}
		},
		"inline verification": func(_ *findings.Report, c *findings.Checked) {
			f := finding("P1", "t")
			f.Verification = frag
			c.Inline = []findings.Finding{f}
		},
		"inline class":    func(_ *findings.Report, c *findings.Checked) { c.Inline = []findings.Finding{withClass(frag)} },
		"body-only title": func(_ *findings.Report, c *findings.Checked) { c.BodyOnly = []findings.Finding{finding("P1", frag)} },
		"rejected reason": func(_ *findings.Report, c *findings.Checked) { c.Rejected = []findings.Rejection{rejected} },
		"rejected title": func(_ *findings.Report, c *findings.Checked) {
			c.Rejected = []findings.Rejection{{Finding: finding("P1", frag), Reason: "r"}}
		},
		"rejected severity": func(_ *findings.Report, c *findings.Checked) {
			c.Rejected = []findings.Rejection{{Finding: finding(frag, "t"), Reason: "r"}}
		},
		"rejected confidence": func(_ *findings.Report, c *findings.Checked) {
			f := finding("P1", "t")
			f.Confidence = frag
			c.Rejected = []findings.Rejection{{Finding: f, Reason: "r"}}
		},
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			rep, chk := report(), findings.Checked{}
			set(&rep, &chk)
			c := &fakeClient{}
			if _, err := PostGuarded(context.Background(), c, "o/r", pr, rep, chk, []string{splitTok}); !errors.Is(err, ErrSecretInOutput) {
				t.Fatalf("PostGuarded() error = %v, want ErrSecretInOutput", err)
			}
			if len(c.reviews) != 0 {
				t.Errorf("posted %d reviews", len(c.reviews))
			}
		})
	}
}

func withFile(v string) findings.Finding  { f := finding("P1", "t"); f.File = v; return f }
func withQuote(v string) findings.Finding { f := finding("P1", "t"); f.Quote = v; return f }
func withFix(v string) findings.Finding   { f := finding("P1", "t"); f.Fix = v; return f }
func withClass(v string) findings.Finding { f := finding("P1", "t"); f.Class = v; return f }

func TestShortPiecesThatOnlyTouchOnceRenderedAreRefused(t *testing.T) {
	// A short secret split in two halves under fragmentLen: the fields are checked
	// in field order with the file and quote between Title and Contract, so only
	// the rendered text, where Title and Contract are side by side, shows it.
	const short = "Ab3dEf9hJk2m"
	f := finding("P1", "Asserts nothing Ab3dEf")
	f.Contract = "9hJk2m must assert"
	c := &fakeClient{}
	_, err := PostGuarded(context.Background(), c, "o/r", pr, report(), findings.Checked{Inline: []findings.Finding{f}}, []string{short})
	if !errors.Is(err, ErrSecretInOutput) {
		t.Fatalf("PostGuarded() error = %v, want ErrSecretInOutput", err)
	}
}

func TestJSONSurrogatePairsDecodeBeforeMatching(t *testing.T) {
	// Mathematical bold letters are outside the BMP, so JSON writes each as a
	// surrogate pair; decoded, then folded, they are the token's letters.
	var b strings.Builder
	for _, r := range splitTok {
		switch {
		case r >= 'a' && r <= 'z':
			hi, lo := utf16Pair(0x1D41A + (r - 'a'))
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
		case r >= 'A' && r <= 'Z':
			hi, lo := utf16Pair(0x1D400 + (r - 'A'))
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
		default:
			b.WriteRune(r)
		}
	}
	if !LeaksText(b.String(), []string{splitTok}) {
		t.Errorf("surrogate-pair escapes of mathematical bold letters were not found: %s", b.String())
	}
}

func utf16Pair(r rune) (uint16, uint16) {
	r -= 0x10000
	return uint16(0xD800 + (r >> 10)), uint16(0xDC00 + (r & 0x3ff))
}

func TestFormsTheGuardMustUndoBeforeMatching(t *testing.T) {
	// Each form is a deterministic, reversible rewrite of the token, so a reader
	// can undo it. All of them rendered as the token or close to it on GitHub.
	var accented, tags, percent, lower strings.Builder
	for i, r := range splitTok {
		accented.WriteString(string(r) + "́") // every letter carries a combining mark
		if r >= 0x20 && r <= 0x7e {
			tags.WriteRune(0xE0000 + r)
		}
		if i%5 == 2 {
			fmt.Fprintf(&percent, "%%%02x", r)
		} else {
			percent.WriteRune(r)
		}
	}
	lower.WriteString(strings.ToLower(splitTok))
	upper := strings.ToUpper(splitTok)
	for name, text := range map[string]string{
		"combining marks on every letter":      accented.String(),
		"Unicode tag characters":               tags.String(),
		"every 5th character as %xx":           percent.String(),
		"lower case":                           lower.String(),
		"upper case":                           upper,
		"a lone surrogate before every escape": strings.ReplaceAll(jsonEscapeAll(splitTok), `\u00`, `\ud800\u00`),
	} {
		if !LeaksText(text, []string{splitTok}) {
			t.Errorf("%s: not found", name)
		}
	}
}

func TestExactlyOneFragmentIsFound(t *testing.T) {
	const tok = "gho_Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6"
	for i := 4; i+fragmentLen <= len(tok); i++ {
		if !LeaksText(tok[i:i+fragmentLen], []string{tok}) {
			t.Errorf("the %d-character piece at %d was not found on its own", fragmentLen, i)
		}
	}
}

func TestEscapesAreDecodedOneLevelAtATimeInBothOrders(t *testing.T) {
	var jsonThenEntity, controls strings.Builder
	for _, r := range splitTok {
		fmt.Fprintf(&jsonThenEntity, "%su0026#%d;", string(rune(92)), r) // JSON decodes to an entity, the entity to the letter
	}
	// Seven characters at a time, joined by each JSON control escape: below a
	// fragment, so only the decoded, joined text holds the token.
	for _, esc := range []string{`\n`, `\t`, `\r`, `\b`, `\f`} {
		controls.Reset()
		for i := 0; i < len(splitTok); i += 7 {
			controls.WriteString(splitTok[i:min(i+7, len(splitTok))] + esc)
		}
		if !LeaksText(controls.String(), []string{splitTok}) {
			t.Errorf("pieces joined by %s were not found", esc)
		}
	}
	if !LeaksText(jsonThenEntity.String(), []string{splitTok}) {
		t.Error("an entity written as a JSON escape was not found")
	}
}

func TestOddSecretsAndOddTextDoNotPanic(t *testing.T) {
	for _, secret := range []string{"x", "ghp_", "päss-wörd-ü-token-1234", "\xff\xfe\xfd\xfc\xfb\xfa\xf9\xf8\xf7", strings.Repeat("a", 3)} {
		for _, text := range []string{"", "trailing backslash \\", `\`, `\u`, `\u12`, `\ud800`, `\ud800A`, "&", "&#", "%", "%4", "%zz"} {
			_ = LeaksText(text, []string{secret})
			_ = LeaksTexts([]string{text, secret}, []string{secret})
		}
	}
	if !LeaksText("päss-wörd-ü-token-1234", []string{"päss-wörd-ü-token-1234"}) {
		t.Error("a non-ASCII secret was not found as itself")
	}
}

func TestAFragmentNeedsFourVaryingCharactersExactly(t *testing.T) {
	q := "abcdefghi" // two windows
	for _, c := range []struct {
		name, sibling string
		want          int
	}{
		{"four differ", "abcdWXYZi", 2},
		{"three differ", "abcdeXYZi", 0},
	} {
		set := map[string]struct{}{}
		addVariedFragments(set, q, c.sibling)
		if len(set) != c.want {
			t.Errorf("%s: kept %d windows, want %d", c.name, len(set), c.want)
		}
	}
}

func TestASiblingChangesEveryCharacterAfterThePrefixWithinItsClass(t *testing.T) {
	s := "gho_aZ9bY8"
	got := sibling(s)
	if got[:4] != "gho_" {
		t.Fatalf("sibling changed the prefix: %q", got)
	}
	for i := 4; i < len(s); i++ {
		if got[i] == s[i] {
			t.Errorf("character %d was not changed: %q", i, got)
		}
		same := func(a, b byte) bool {
			cls := func(c byte) int {
				switch {
				case c >= '0' && c <= '9':
					return 0
				case c >= 'a' && c <= 'z':
					return 1
				}
				return 2
			}
			return cls(a) == cls(b)
		}
		if !same(got[i], s[i]) {
			t.Errorf("character %d left its class: %q -> %q", i, s, got)
		}
	}
	if sibling("noprefixTOKEN123") == "noprefixTOKEN123" {
		t.Error("a secret with no known prefix was not changed")
	}
}

func TestJSONUnescapeAgreesWithEncodingJSONWhereBothSucceed(t *testing.T) {
	// A reader decodes with a real JSON decoder, so any text it decodes to must be
	// what the guard sees. The generator mixes escapes, lone and paired surrogates
	// and plain characters.
	rng := rand.New(rand.NewSource(1))
	bs := string(rune(92))
	pieces := []string{bs + "u0041", bs + "u00e9", bs + "ud800", bs + "udc00", bs + "ud83d", bs + "ude00", bs + "n", bs + "t", bs + "\"", bs + bs, bs + "/", "a", "Z", "7", "-", "é", bs + "u", bs + "x", bs}
	for i := 0; i < 20000; i++ {
		var b strings.Builder
		for j := rng.Intn(8) + 1; j > 0; j-- {
			b.WriteString(pieces[rng.Intn(len(pieces))])
		}
		var want string
		if err := json.Unmarshal([]byte(`"`+b.String()+`"`), &want); err != nil {
			continue // not a valid JSON string; nothing to compare
		}
		if got := jsonUnescape(b.String()); got != want {
			t.Fatalf("jsonUnescape(%q) = %q, encoding/json gives %q", b.String(), got, want)
		}
	}
}

func TestADenseFloodOfEscapesIsCheapToCheck(t *testing.T) {
	start := time.Now()
	LeaksText(strings.Repeat(`\n`, 500000), []string{splitTok})
	LeaksText(strings.Repeat(`A`, 170000), []string{splitTok})
	LeaksText(strings.Repeat(`&amp;`, 200000), []string{splitTok})
	LeaksText(strings.Repeat(`%41`, 300000), []string{splitTok})
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("four 1 MB floods took %v", d)
	}
}

func TestPercentDecodeOnlyDecodesTwoHexDigits(t *testing.T) {
	for in, want := range map[string]string{
		"%41%zz%4": "A%zz%4", "%4g": "%4g", "100%": "100%", "%": "%", "%%41": "%A", "a%2Fb": "a/b", "no escapes": "no escapes",
	} {
		if got := percentDecode(in); got != want {
			t.Errorf("percentDecode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRandomByteSecretsNeverPanicTheNeedleBuilder(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 400; i++ {
		b := make([]byte, 1+rng.Intn(60))
		rng.Read(b)
		s := string(b)
		_ = LeaksText("some text "+s, []string{s})
		_ = LeaksTexts([]string{"a", s, "b"}, []string{s})
	}
}

func TestTagCharactersNeverReachAPostedReview(t *testing.T) {
	// The tag block is invisible and mirrors ASCII; GitHub shows it as the text.
	var tags strings.Builder
	for _, r := range "see the token" {
		tags.WriteRune(0xE0000 + r)
	}
	f := finding("P1", "t")
	f.Contract = "plain " + tags.String() + string(rune(0xE0001)) + string(rune(0xE007F))
	got := renderFinding(f, false)
	for _, r := range got {
		if r >= 0xE0000 && r <= 0xE007F {
			t.Fatalf("the rendered finding carries tag character U+%X:\n%q", r, got)
		}
	}
}
