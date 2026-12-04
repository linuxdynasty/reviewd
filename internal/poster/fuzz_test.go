package poster

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// fuzzToken builds a token-shaped secret from seed. No real or literal token is
// stored in the repository.
func fuzzToken(seed []byte) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := []byte("ghp_")
	for i := 0; i < 36; i++ {
		c := i * 7
		if len(seed) > 0 {
			c = int(seed[i%len(seed)])
		}
		b = append(b, alphabet[c%len(alphabet)])
	}
	return string(b)
}

// each formats every byte of s with format and joins the results with sep.
func each(s, format, sep string) string {
	parts := make([]string, len(s))
	for i := range len(s) {
		parts[i] = fmt.Sprintf(format, s[i])
	}
	return strings.Join(parts, sep)
}

// alternatePercent percent-encodes every second byte of s, which no needle holds
// as it is.
func alternatePercent(s string) string {
	var b strings.Builder
	for i := range len(s) {
		if i%2 == 0 {
			fmt.Fprintf(&b, "%%%02X", s[i])
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// leakForms are the ways of writing a secret that the guard documents. Those
// marked escaped must be decoded first, so the fuzz target keeps them on lines
// of their own: text glued to an escape can change what the escape says.
var leakForms = []struct {
	name    string
	escaped bool
	write   func(string) string
}{
	{"raw", false, func(s string) string { return s }},
	{"base64", false, func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }},
	{"git header", false, func(s string) string { return base64.StdEncoding.EncodeToString([]byte("x-access-token:" + s)) }},
	{"inside base64", false, func(s string) string { return base64.StdEncoding.EncodeToString([]byte("Bearer " + s + "\n")) }},
	{"hex", false, func(s string) string { return hex.EncodeToString([]byte(s)) }},
	{"upper hex", false, func(s string) string { return strings.ToUpper(hex.EncodeToString([]byte(s))) }},
	{"spread", false, func(s string) string { return strings.Join(strings.Split(s, ""), " .-") }},
	{"reversed", false, reverseString},
	{"percent", true, func(s string) string { return each(s, "%%%02X", "") }},
	{"partly percent", true, alternatePercent},
	{"json escapes", true, func(s string) string { return each(s, `\u%04x`, "") }},
	{"decimal entities", true, func(s string) string { return each(s, "&#%d;", "") }},
	{"hex entities", true, func(s string) string { return each(s, "&#x%x;", "") }},
	{"decimal entities twice", true, func(s string) string { return each(s, "&amp;#%d;", "") }},
	{"hex entities twice", true, func(s string) string { return each(s, "&amp;#x%x;", "") }},
	{"0x bytes", true, func(s string) string { return each(s, "0x%02x", ", ") }},
	{"backslash x bytes", true, func(s string) string { return each(s, `\x%02x`, "") }},
}

// FuzzLeaksText checks that the guard finds a secret written in any documented
// form inside arbitrary text, and finds nothing where there is nothing.
func FuzzLeaksText(f *testing.F) {
	for i := range leakForms {
		f.Add([]byte("seed"), uint8(i), "before ", " after", uint8(i), uint8(i*3))
	}
	// Tokens with many "x" followed by two hex digits.
	for i := range leakForms {
		f.Add([]byte{23, 55, 56, 1}, uint8(i), `\`, "%4", uint8(0), uint8(0))
	}
	f.Fuzz(func(t *testing.T, seed []byte, form uint8, before, after string, at, size uint8) {
		secret := fuzzToken(seed)
		secrets := []string{secret}
		fm := leakForms[int(form)%len(leakForms)]
		text := before + fm.write(secret) + after
		if fm.escaped {
			text = before + "\n" + fm.write(secret) + "\n" + after
		}
		if !LeaksText(text, secrets) {
			t.Fatalf("%s form of %s not found in %q", fm.name, secret, text)
		}

		// Any run of fragmentLen characters or more after the prefix is a leak.
		body := secret[len("ghp_"):]
		from := int(at) % (len(body) - fragmentLen + 1)
		n := fragmentLen + int(size)%(len(body)-from-fragmentLen+1)
		if piece := body[from : from+n]; !LeaksText(before+piece+after, secrets) {
			t.Fatalf("fragment %q of %s not found", piece, secret)
		}

		// A secret cut into neighboring texts, each too short to count on its
		// own, is whole when they are read together, in either order.
		width := 1 + int(at)%(fragmentLen-1)
		var pieces, backwards []string
		for rest := secret; rest != ""; {
			k := min(width, len(rest))
			pieces = append(pieces, rest[:k])
			backwards = append([]string{rest[:k]}, backwards...)
			rest = rest[k:]
		}
		if !LeaksTexts(pieces, secrets) || !LeaksTexts(backwards, secrets) {
			t.Fatalf("%s cut into pieces of %d not found", secret, width)
		}

		// With no secret, or with text that holds no letter, digit or escape,
		// there is nothing to find.
		if LeaksText(text, nil) || LeaksText(text, []string{""}) {
			t.Fatalf("found a leak with no secret to look for in %q", text)
		}
		blank := strings.Repeat(" .-_!", len(before)%50) + strings.Repeat("\n", len(after)%50)
		if LeaksText(blank, secrets) {
			t.Fatalf("found %s in %q", secret, blank)
		}

		// The cache of needles must not change the answer.
		fresh := buildLeakNeedles(secrets)
		if got, want := LeaksText(before+after, secrets), fresh.in(before+after); got != want {
			t.Fatalf("cached needles say %t, fresh ones %t, for %q", got, want, before+after)
		}
	})
}

// FuzzDefuse holds clean, which defuses engine text, and fence, which holds the
// quoted code, to what they promise about anything posted.
func FuzzDefuse(f *testing.F) {
	for _, seed := range []string{
		"@octocat and team@org/name", "![x](http://example.test/p)", "[a][b] [c]: d", "<img src=x> <!-- c --> <<a",
		"&#64; &amp; &&lt a && b", "$x$ $$y$$", "```math\nx\n```\n~~~~", "\x1b]52;c;\x07 \u0085 \U000E0041",
		"!\x00[a]\x01(b) <\x02a", "\xff\xfe@\xc3", "-----BEGIN RSA PRIVATE KEY-----\nabc", "`````",
	} {
		f.Add(seed, []byte("seed"))
	}
	f.Fuzz(func(t *testing.T, s string, seed []byte) {
		out := clean(s)
		if !utf8.ValidString(out) {
			t.Fatalf("clean(%q) is not valid UTF-8: %q", s, out)
		}
		for _, live := range []string{"![", "](", "][", "]:", "$", "```", "~~~"} {
			if strings.Contains(out, live) {
				t.Fatalf("clean(%q) kept %q: %q", s, live, out)
			}
		}
		for i, r := range out {
			rest := out[i+utf8.RuneLen(r):]
			switch {
			case r == '@' && !strings.HasPrefix(rest, zeroWidthSpace):
				t.Fatalf("clean(%q) kept a live mention: %q", s, out)
			case r == '<' && htmlOpen.MatchString(out[i:min(i+2, len(out))]):
				t.Fatalf("clean(%q) kept markup: %q", s, out)
			case r == '&' && ampersandStart.MatchString(out[i:min(i+2, len(out))]) &&
				!strings.HasPrefix(rest, "amp;") && !strings.HasPrefix(rest, "lt;"):
				t.Fatalf("clean(%q) kept an entity: %q", s, out)
			case r != '\n' && r != '\t' && (r < 0x20 || r >= 0x7f && r <= 0x9f || r >= 0xE0000 && r <= 0xE007F):
				t.Fatalf("clean(%q) kept control character %U", s, r)
			}
		}
		if secretShapes.MatchString(out) {
			t.Fatalf("clean(%q) kept a credential shape: %q", s, out)
		}
		token := fuzzToken(seed)
		got := clean(s + "\n" + token[:10] + "\x00" + token[10:] + "\n" + s)
		if !strings.Contains(out, token[4:]) && strings.Contains(got, token[4:]) {
			t.Fatalf("clean kept a token split by a control character: %q", got)
		}

		block := fence(s)
		mark := block[:len(block)-len(strings.TrimLeft(block, "`"))]
		inner, opened := strings.CutPrefix(block, mark+"\n")
		inner, closed := strings.CutSuffix(inner, "\n"+mark)
		if len(mark) < 3 || !opened || !closed || strings.Contains(inner, mark) {
			t.Fatalf("fence(%q) can be closed from inside: %q", s, block)
		}
	})
}
