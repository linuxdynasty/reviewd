package poster

import "strings"

// PlainText prepares engine text that is kept or printed outside a posted
// review: it drops control characters other than newline and tab, so the text
// cannot drive a terminal, and redacts secret-shaped strings, as posted text is
// redacted. It does not defuse Markdown, so it is not safe to post.
func PlainText(s string) string { return redactSecrets(strings.Map(dropControl, s)) }
