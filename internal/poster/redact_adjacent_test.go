package poster

import (
	"strings"
	"testing"
)

// tokenKind is one kind of credential that redactSecrets knows. The prefix is
// joined from pieces, and the body made at run time, so that no token-shaped
// literal is stored in the repository.
type tokenKind struct {
	name   string
	prefix string
	// body shapes raw, which must be 36 letters and digits, into a body this
	// kind accepts.
	body func(raw string) string
}

var tokenKinds = []tokenKind{
	{"ghp", "gh" + "p_", func(raw string) string { return raw }},
	{"gho", "gh" + "o_", func(raw string) string { return raw }},
	{"github_pat", "github" + "_pat_", func(raw string) string { return raw[:18] + "_" + raw[18:] }},
	{"sk", "sk" + "-", func(raw string) string { return raw }},
	{"xoxb", "xo" + "xb-", func(raw string) string { return raw[:12] + "-" + raw[12:] }},
	{"xoxb with --", "xo" + "xb-", func(raw string) string { return raw[:12] + "--" + raw[12:] }},
	{"AKIA", "AK" + "IA", func(raw string) string { return strings.ToUpper(raw[:16]) }},
}

// tokenJoiners are the characters, if any, that sit between two adjacent tokens
// and can belong to a token themselves.
var tokenJoiners = []string{"", "-", "_"}

func (k tokenKind) token(raw string) string { return k.prefix + k.body(raw) }

const redacted = "[redacted secret]"

// leftover returns what redactSecrets left of s besides its redaction notes.
func leftover(s string) string { return strings.ReplaceAll(redactSecrets(s), redacted, "") }

func TestAdjacentTokensAreAllRedacted(t *testing.T) {
	raw := strings.Repeat("Ab1C", 9)
	for _, first := range tokenKinds {
		for _, second := range tokenKinds {
			for _, j := range tokenJoiners {
				got := leftover("a " + first.token(raw) + j + second.token(raw) + " z")
				// Only the joiner may stay between the two notes.
				if got != "a  z" && got != "a "+j+" z" {
					t.Errorf("%s%q%s: left %q", first.name, j, second.name, got)
				}
			}
		}
		three := first.token(raw) + first.token(raw) + first.token(raw)
		if got := leftover(three); got != "" {
			t.Errorf("three %s tokens: left %q", first.name, got)
		}
	}
	// An AWS key ID prefix with too few characters of its own, glued to a real
	// key, must not use up the start of that key and leave the rest of it.
	prefix := "AK" + "IA"
	key := prefix + strings.ToUpper(raw[:16])
	for n := range 17 {
		if got := leftover("a " + prefix + strings.ToUpper(raw[:n]) + key + " z"); got != "a  z" {
			t.Errorf("AWS prefix and %d characters before a key: left %q", n, got)
		}
	}
}

func TestATokenBeforeAPrivateKeyDoesNotUncoverTheKey(t *testing.T) {
	raw := strings.Repeat("Ab1C", 9)
	blocks := map[string]string{
		"terminated":   pemBlock("RSA PRIVATE KEY"),
		"unterminated": "-----BEGIN OPENSSH PRIVATE KEY-----\n" + pemBody,
	}
	for _, k := range tokenKinds {
		for name, block := range blocks {
			for _, j := range append([]string{"\n"}, tokenJoiners...) {
				got := leftover(k.token(raw) + j + block)
				if got != "" && got != j {
					t.Errorf("%s%q then a %s key: left %q", k.name, j, name, got)
				}
			}
		}
	}
}

// A Slack token is matched by two patterns, and one that follows another token
// is matched in part by each. Matches that overlap make one note.
func TestOverlappingMatchesMakeOneNote(t *testing.T) {
	raw := strings.Repeat("Ab1C", 9)
	slack := "xo" + "xb-" + raw[:12] + "--" + raw[12:]
	ghp := "gh" + "p_" + raw
	for in, want := range map[string]string{
		slack:                     redacted,
		"a " + slack + " z":       "a " + redacted + " z",
		ghp + slack + " z":        redacted + " z",
		slack + " " + slack:       redacted + " " + redacted,
		slack + "_" + ghp + "--k": redacted + "--k",
		// The Slack pattern's match comes before a later token of the other.
		ghp + slack + " " + ghp: redacted + " " + redacted,
	} {
		if got := redactSecrets(in); got != want {
			t.Errorf("%d characters redacted to %q, want %q", len(in), got, want)
		}
	}
}

// A "-" is part of a token only before a letter, digit or "_", so a run of
// dashes, such as a Markdown rule, stays.
func TestRedactionStopsAtARunOfDashes(t *testing.T) {
	raw := strings.Repeat("Ab1C", 9)
	for _, k := range tokenKinds {
		if strings.HasPrefix(k.name, "xoxb") {
			continue // its body may hold any number of "-"
		}
		if got := leftover(k.token(raw) + "--keep"); got != "--keep" {
			t.Errorf("%s: left %q", k.name, got)
		}
	}
}
