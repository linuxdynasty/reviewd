package poster

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// decodedForms returns text, then the forms a reader gets by undoing its
// escapes in at most three rounds, stopping when nothing changes. A round undoes
// one layer of JSON escapes, then HTML entities, then percent escapes. Between
// rounds hex written with a 0x, \x or x prefix loses the prefix, so an escape
// that the removal uncovers is undone by the next round. A secret can itself
// hold "x" and two hex digits, which the removal would cut out of it, so each
// round's result is kept both before and after the removal, and the rounds also
// run with no removal at all. That does not cover every mix: nesting deeper
// than three rounds is missed, and so may be a secret with its own "x" whose
// escapes need the removal before one round and no removal before a later one.
// A form equal to an earlier one is left out. Each round also covers a single
// decoding, since a decoder leaves text without that kind of escape as it is.
func decodedForms(text string) []string {
	forms := []string{text}
	add := func(f string) {
		for _, have := range forms {
			if f == have {
				return
			}
		}
		forms = append(forms, f)
	}
	// cur has hex prefixes removed after every round; plain never does.
	cur, plain := text, text
	for round := 0; round < 3; round++ {
		decoded := unescape(cur)
		nextPlain := decoded
		if plain != cur {
			nextPlain = unescape(plain)
		}
		next := hexUnprefix(decoded)
		add(decoded)
		add(next)
		add(nextPlain)
		if next == cur && nextPlain == plain {
			break
		}
		cur, plain = next, nextPlain
	}
	return forms
}

// unescape undoes one layer of JSON escapes, then HTML entities, then percent
// escapes.
func unescape(s string) string {
	return percentDecode(html.UnescapeString(jsonUnescape(s)))
}

// hexPair matches two hex digits written as 0xNN, \xNN or xNN.
var hexPair = regexp.MustCompile(`(?i)(?:0x|x)([0-9a-f]{2})`)

// hexUnprefix replaces each hex pair written with a 0x, \x or x prefix by its two
// digits, which the needles hold as plain hex. Text that was not hex loses an
// x, and only in this decoded form; the text is checked as it was too.
func hexUnprefix(s string) string {
	return hexPair.ReplaceAllString(s, "$1")
}

// percentDecode decodes every well-formed %XX in s and leaves the rest as it is.
// The needles hold the percent-encoded token, but only as a whole; this undoes
// an encoding of a few characters at a time.
func percentDecode(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			v, _ := strconv.ParseUint(s[i+1:i+3], 16, 8)
			b.WriteByte(byte(v))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// jsonUnescape decodes the escapes of a JSON string that are valid on their own
// (\uXXXX with surrogate pairs, \n, \t, \r, \b, \f, \", \\ and \/) and leaves
// everything else as it is. It never fails, so an engine cannot hide text behind
// an escape that makes a whole-string decoder give up.
func jsonUnescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			i++
			continue
		}
		switch c := s[i+1]; c {
		case 'u':
			r, n := hexRune(s[i+2:])
			if n == 0 {
				b.WriteByte(s[i])
				i++
				continue
			}
			used := 2 + n
			if utf16.IsSurrogate(r) {
				// A high surrogate takes the next escape only if it is a low
				// surrogate, as in encoding/json. Any other escape after it, and
				// a lone low surrogate, is decoded on its own.
				if r2, n2 := lowSurrogate(s[i+used:]); r < 0xDC00 && n2 > 0 {
					r, used = utf16.DecodeRune(r, r2), used+n2
				} else {
					r = utf8.RuneError
				}
			}
			b.WriteRune(r)
			i += used
		case 'n':
			b.WriteByte('\n')
			i += 2
		case 't':
			b.WriteByte('\t')
			i += 2
		case 'r':
			b.WriteByte('\r')
			i += 2
		case 'b':
			b.WriteByte('\b')
			i += 2
		case 'f':
			b.WriteByte('\f')
			i += 2
		case '"', '\\', '/':
			b.WriteByte(c)
			i += 2
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String()
}

// hexRune reads four hex digits at the start of s and returns the rune and 4,
// or 0 when s does not start with four hex digits.
func hexRune(s string) (rune, int) {
	if len(s) < 4 {
		return 0, 0
	}
	v, err := strconv.ParseUint(s[:4], 16, 32)
	if err != nil {
		return 0, 0
	}
	return rune(v), 4
}

// lowSurrogate reads a following \uXXXX escape and returns its rune and its
// length, or 0 when s does not start with one.
func lowSurrogate(s string) (rune, int) {
	if len(s) < 6 || s[0] != '\\' || s[1] != 'u' {
		return 0, 0
	}
	r, n := hexRune(s[2:])
	if n == 0 || r < 0xDC00 || r > 0xDFFF {
		return 0, 0
	}
	return r, 2 + n
}
