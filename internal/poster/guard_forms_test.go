package poster

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"testing"
	"time"
)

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
	pieces := []string{bs + "u0041", bs + "u00e9", bs + "ud800", bs + "udc00", bs + "ud83d", bs + "ude00", bs + "ue000", bs + "n", bs + "t", bs + "\"", bs + bs, bs + "/", "a", "Z", "7", "-", "é", bs + "u", bs + "x", bs}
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
	// Each limit is a multiple of what ordinary text of the same size costs in
	// the same run, so that a slow host or the race detector stretches both
	// sides alike. The ordinary text has no escape: no decoder rewrites it, so a
	// slow decoder does not slow the baseline along with the floods. A linear
	// check keeps each flood near the ordinary cost; one that copies its output
	// for every escape does not.
	const size = 1 << 19
	flood := func(unit string) string { return strings.Repeat(unit, size/len(unit)) }
	cost := func(text string) time.Duration {
		start := time.Now()
		LeaksText(text, []string{splitTok})
		return time.Since(start)
	}
	plain := flood("an ordinary sentence of review text. ")
	if n := len(decodedForms(plain)); n != 1 {
		t.Fatalf("the ordinary text makes %d forms, want 1", n)
	}
	cost("builds and caches the needles")
	ordinary := cost(plain)
	check := func(unit string, limit time.Duration) {
		d := cost(flood(unit))
		t.Logf("flood of %q: %v, %.1f times the ordinary %v", unit, d, float64(d)/float64(ordinary), ordinary)
		if d > limit*ordinary {
			t.Errorf("a flood of %q took %v, over %d times the %v of ordinary text", unit, d, limit, ordinary)
		}
	}

	bs := string(rune(92))
	for _, unit := range []string{bs + "n", bs + "u0041", "&amp;", "%41"} {
		if len(decodedForms(unit)) < 2 {
			t.Fatalf("%q is not an escape the check decodes", unit)
		}
		check(unit, 4)
	}
	// The worst case makes the most forms, so a check that already failed above
	// would run it into the package timeout.
	if t.Failed() {
		return
	}

	// The most work a text can cause: an "x" and two hex digits behind one, two
	// and three layers of escapes, so every round makes new forms, with and
	// without the prefix removal.
	worst := "%7841 %257841 %25257841 "
	if n := len(decodedForms(flood(worst))); n != 9 {
		t.Fatalf("the worst-case flood makes %d forms, want 9", n)
	}
	check(worst, 20)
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

func TestHexWithPrefixesIsFound(t *testing.T) {
	for name, fn := range map[string]func(byte) string{
		"0x":          func(c byte) string { return fmt.Sprintf("0x%02x ", c) },
		"0x comma":    func(c byte) string { return fmt.Sprintf("0x%02X, ", c) },
		"backslash x": func(c byte) string { return fmt.Sprintf("%sx%02x", string(rune(92)), c) },
		"x only":      func(c byte) string { return fmt.Sprintf("x%02x ", c) },
	} {
		for _, tok := range []string{splitTok, patTok} {
			var b strings.Builder
			for i := 0; i < len(tok); i++ {
				b.WriteString(fn(tok[i]))
			}
			if !LeaksText(b.String(), []string{tok}) {
				t.Errorf("%s: hex with a prefix was not found for %.10s…", name, tok)
			}
		}
	}
	if LeaksText("max12 index 0x1F and x-width 0x20", []string{splitTok}) {
		t.Error("ordinary text with hex-looking words was flagged")
	}
}

func TestBase64OfAnyPieceOfTheTokenIsFound(t *testing.T) {
	// Every substring of at least six bytes, as base64 at each alignment inside a
	// larger encoding, std and URL alphabets, padded and raw.
	for _, tok := range []string{splitTok, "gho_Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6", patTok} {
		body, start := tok, 0
		for _, p := range tokenPrefixes {
			if strings.HasPrefix(tok, p) {
				start = len(p) // a piece of the fixed prefix is not secret
				break
			}
		}
		for a := start; a < len(body); a++ {
			for b := a + 6; b <= len(body); b++ {
				for lead := 0; lead < 3; lead++ {
					// After filler bytes the first and last groups are shared with
					// the neighbours, so a short piece has fewer than fragmentLen
					// characters of its own: it needs three more bytes to have eight.
					if lead > 0 && b-a < 9 {
						continue
					}
					for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding, base64.StdEncoding, base64.URLEncoding} {
						raw := strings.Repeat("A", lead) + body[a:b]
						text := enc.EncodeToString([]byte(raw))
						// the characters that depend on the filler or on what follows are cut
						if !LeaksText("xx "+text+" yy", []string{tok}) {
							t.Fatalf("base64 of token[%d:%d] after %d filler bytes was not found (%s)", a, b, lead, text)
						}
					}
				}
			}
		}
	}
}

func TestTheNeedleCacheIsSafeForConcurrentUse(t *testing.T) {
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				_ = LeaksText("some text", []string{fmt.Sprintf("secret-%d-%d-abcdefgh", g, i%17)})
			}
		}(g)
	}
	wg.Wait()
}

func TestAnEmptySecretNeverFlagsAnything(t *testing.T) {
	if LeaksText("hello", []string{""}) || LeaksTexts([]string{"a", "b"}, []string{"", ""}) {
		t.Error("an empty secret flagged ordinary text")
	}
}

func TestControlAndTagCharactersAreDroppedFromAQuoteToo(t *testing.T) {
	f := finding("P1", "t")
	f.Quote = "x := 1" + string(rune(0x1b)) + "[31m" + string(rune(0xE0041)) + string(rune(0x07))
	got := renderFinding(f, false)
	for _, r := range got {
		if r == 0x1b || r == 0x07 || (r >= 0xE0000 && r <= 0xE007F) {
			t.Fatalf("the quote carries a control or tag character U+%X:\n%q", r, got)
		}
	}
}

func TestEntityDecodedPercentEscapesAreFound(t *testing.T) {
	var b strings.Builder
	for i := 0; i < len(splitTok); i++ {
		fmt.Fprintf(&b, "&#37;%02x", splitTok[i]) // the entity decodes to a percent sign, then %xx to the letter
	}
	if !LeaksText(b.String(), []string{splitTok}) {
		t.Error("percent escapes produced by entity decoding were not found")
	}
	for in, want := range map[string]string{"%9F": "\x9f", "%9f": "\x9f", "%fF": "\xff", "%00": "\x00", "%0a%0A": "\n\n"} {
		if got := percentDecode(in); got != want {
			t.Errorf("percentDecode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTextEndingInAShortEscapeDoesNotPanic(t *testing.T) {
	for _, in := range []string{string(rune(92)) + "u123", string(rune(92)) + "u12", string(rune(92)) + "ud800" + string(rune(92)) + "u12", "&#", "&#x", "%4", "0x", "x4"} {
		_ = LeaksText(in, []string{splitTok})
		_ = jsonUnescape(in)
	}
}

func TestEncodingsNestedInEachOtherAreUndoneInEitherOrder(t *testing.T) {
	bs := string(rune(92))
	each := func(f func(c byte) string) string {
		var b strings.Builder
		for i := 0; i < len(splitTok); i++ {
			b.WriteString(f(splitTok[i]))
		}
		return b.String()
	}
	for name, text := range map[string]string{
		"an entity of an entity":         each(func(c byte) string { return fmt.Sprintf("&amp;#%d;", c) }),
		"a JSON escape of a JSON escape": each(func(c byte) string { return fmt.Sprintf("%s%su%04x", bs, bs, c) }),
		"three levels of entity":         each(func(c byte) string { return fmt.Sprintf("&amp;amp;#%d;", c) }),
		"percent of percent":             each(func(c byte) string { return fmt.Sprintf("%%25%02x", c) }),
		"percent then entity":            each(func(c byte) string { return fmt.Sprintf("&#37;%02x", c) }),
		"entity then JSON":               each(func(c byte) string { return fmt.Sprintf("&bsol;u%04x", c) }),
	} {
		if !LeaksText(text, []string{splitTok}) {
			t.Errorf("%s: not found", name)
		}
	}
}
