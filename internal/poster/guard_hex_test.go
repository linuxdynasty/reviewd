package poster

import (
	"fmt"
	"strings"
	"testing"
)

// TestUndoingHexPrefixesKeepsTheSecretsOwnX guards the decoded forms against
// the 0x, \x and x prefix removal: a secret that holds "x" and two hex digits
// must still be found when it is written with escapes, because that "x" is part
// of the secret and not a prefix.
func TestUndoingHexPrefixesKeepsTheSecretsOwnX(t *testing.T) {
	secret := "ghp_" + strings.Repeat("x34b", 9) // token-shaped, not a token
	write := func(s, format string) string {
		var b strings.Builder
		for _, c := range []byte(s) {
			fmt.Fprintf(&b, format, c)
		}
		return b.String()
	}
	for name, text := range map[string]string{
		"json escapes":                   write(secret, `\u%04x`),
		"decimal entities":               write(secret, "&#%d;"),
		"hex entities":                   write(secret, "&#x%x;"),
		"hex entities escaped twice":     write(secret, "&amp;#x%x;"),
		"a fragment as json escapes":     write(secret[4:16], `\u%04x`),
		"a fragment as decimal entities": write(secret[4:16], "&#%d;"),
	} {
		if !LeaksText("before "+text+" after", []string{secret}) {
			t.Errorf("%s: the secret was not found", name)
		}
	}
}
