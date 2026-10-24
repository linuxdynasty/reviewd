package poster

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestLeaksTextFindsASecretInAnyGuardedForm(t *testing.T) {
	const tok = "ghp_Zx81QmN4vT7bKd02LwRcYe5HsUa9FjXo3Pq6"
	for name, text := range map[string]string{
		"raw":     "path/" + tok + ".txt",
		"base64":  "x" + base64.StdEncoding.EncodeToString([]byte(tok)) + "y",
		"spread":  strings.Join(strings.Split(tok, ""), "-"),
		"percent": percentEncodeAll([]byte(tok), true),
	} {
		if !LeaksText(text, []string{tok}) {
			t.Errorf("%s form of the token was not found", name)
		}
	}
	if LeaksText("gen/other.go", []string{tok}) || LeaksText(tok, nil) {
		t.Error("clean text, or no secrets, reported a leak")
	}
}
