package poster

import (
	"strings"
	"unicode"
)

// PlainText prepares engine text that is kept or printed outside a posted
// review. It drops control characters other than newline and tab, so the text
// cannot drive a terminal, and the runes that could hide or visually reorder
// it, and turns line and paragraph separators into spaces. It then redacts
// secret-shaped strings, as posted text is redacted; the order matters, since
// an invisible rune inside a key would otherwise keep it from matching. It does
// not defuse Markdown, so it is not safe to post.
func PlainText(s string) string { return redactSecrets(strings.Map(plainRune, s)) }

// hiddenRunes are the runes that render as nothing or change how their
// neighbors are laid out. Cf holds the bidi embeddings, overrides, isolates and
// marks, the zero-width characters and the tags. The other two tables hold the
// invisible runes Unicode does not class as Cf, such as the combining grapheme
// joiner, the Hangul fillers and the variation selectors. Dropping them all
// also drops the joiners and selectors some emoji and scripts are shaped with,
// and the few Cf signs that are visible, which a report can do without.
var hiddenRunes = []*unicode.RangeTable{unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector}

// plainRune is the strings.Map function of PlainText.
func plainRune(r rune) rune {
	switch {
	case unicode.In(r, unicode.Zl, unicode.Zp):
		return ' '
	case unicode.In(r, hiddenRunes...):
		return -1
	}
	return dropControl(r)
}
