package poster

import (
	"strings"
	"testing"
	"unicode"
)

func TestPlainTextDropsRunesThatHideOrReorderText(t *testing.T) {
	for name, r := range map[string]rune{
		"left-to-right embedding":   '\u202a',
		"right-to-left embedding":   '\u202b',
		"pop directional format":    '\u202c',
		"left-to-right override":    '\u202d',
		"right-to-left override":    '\u202e',
		"left-to-right isolate":     '\u2066',
		"right-to-left isolate":     '\u2067',
		"first strong isolate":      '\u2068',
		"pop directional isolate":   '\u2069',
		"left-to-right mark":        '\u200e',
		"right-to-left mark":        '\u200f',
		"arabic letter mark":        '\u061c',
		"zero width space":          '\u200b',
		"zero width non-joiner":     '\u200c',
		"zero width joiner":         '\u200d',
		"word joiner":               '\u2060',
		"byte order mark":           '\ufeff',
		"soft hyphen":               '\u00ad',
		"invisible separator":       '\u2063',
		"deprecated format control": '\u206a',
		"interlinear annotation":    '\ufff9',
		"combining grapheme joiner": '\u034f',
		"hangul filler":             '\u3164',
		"variation selector":        '\ufe0f',
		"supplementary selector":    '\U000e0100',
		"tag character":             '\U000e0041',
	} {
		if got := PlainText("a" + string(r) + "b"); got != "ab" {
			t.Errorf("%s: PlainText = %q, want \"ab\"", name, got)
		}
	}
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if unicode.Is(unicode.Bidi_Control, r) && PlainText(string(r)) != "" {
			t.Errorf("PlainText keeps the bidi control %U", r)
		}
	}
}

// A separator ends a line in some renderers; a space keeps the words apart.
func TestPlainTextTurnsLineAndParagraphSeparatorsIntoSpaces(t *testing.T) {
	if got, want := PlainText("a\u2028b\u2029c"), "a b c"; got != want {
		t.Errorf("PlainText = %q, want %q", got, want)
	}
}

func TestPlainTextKeepsVisibleTextNewlinesAndTabs(t *testing.T) {
	s := "caf\u00e9 \u05d0\u05d1 e\u0301 \u4e2d \u26a0\n\tnext"
	if got := PlainText(s); got != s {
		t.Errorf("PlainText = %q, want it unchanged", got)
	}
}

// An invisible rune inside a key must not get it past the redaction and then be
// removed, which would store the key whole.
func TestPlainTextRedactsASecretSplitByAnInvisibleRune(t *testing.T) {
	for _, r := range []string{"\u200b", "\u202e", "\u034f", "\ufe0f"} {
		got := PlainText("key AKIA" + r + strings.Repeat("A", 16))
		if want := "key [redacted secret]"; got != want {
			t.Errorf("split by %q: PlainText = %q, want %q", r, got, want)
		}
	}
}
