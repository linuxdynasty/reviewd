package poster

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

// pemBody is the base64 body of a fake key. It must never reach a posted review.
const pemBody = "b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtzc2gtZW"

// pemBlock builds a multi-line PEM block with the given label.
func pemBlock(label string) string {
	return "-----BEGIN " + label + "-----\n" + pemBody + "\nQ2hlY2tUaGlzSXNOb3RBUmVhbEtleQ==\n-----END " + label + "-----"
}

// postedText joins every part of every posted review: bodies and inline comments.
func postedText(c *fakeClient) string {
	var b strings.Builder
	for _, r := range c.reviews {
		b.WriteString(r.Body + "\n")
		for _, cm := range r.Comments {
			b.WriteString(cm.Body + "\n")
		}
	}
	return b.String()
}

func TestAPrivateKeyBlockIsRedactedThroughItsEndMarker(t *testing.T) {
	for _, label := range []string{"PRIVATE KEY", "OPENSSH PRIVATE KEY", "RSA PRIVATE KEY", "EC PRIVATE KEY", "ENCRYPTED PRIVATE KEY", "PGP PRIVATE KEY BLOCK"} {
		t.Run(label, func(t *testing.T) {
			rep := report()
			rep.NotChecked = []string{"go test printed " + pemBlock(label) + " and then stopped"}
			f := finding("P1", "key in fixture")
			f.Verification = "read the file: " + pemBlock(label) + " end of file"
			f.Quote = pemBlock(label)
			c := &fakeClient{}
			chk := findings.Checked{Inline: []findings.Finding{f}, BodyOnly: []findings.Finding{f}}
			if _, err := PostGuarded(context.Background(), c, "o/r", pr, rep, chk, nil); err != nil {
				t.Fatal(err)
			}
			all := postedText(c)
			for _, leak := range []string{"BEGIN", "END " + label, pemBody, "Q2hlY2tUaGlz"} {
				if strings.Contains(all, leak) {
					t.Errorf("part of the key block (%q) was posted:\n%s", leak, all)
				}
			}
			for _, keep := range []string{"go test printed ", " and then stopped", "read the file: ", " end of file", "[redacted secret]"} {
				if !strings.Contains(all, keep) {
					t.Errorf("redaction removed the surrounding text %q:\n%s", keep, all)
				}
			}
		})
	}
}

func TestAPrivateKeyWithoutAnEndMarkerIsRedactedToTheEndOfTheValue(t *testing.T) {
	rep := report()
	rep.NotChecked = []string{"first entry before-marker -----BEGIN OPENSSH PRIVATE KEY-----\n" + pemBody + "\nmore key lines", "second entry stays readable"}
	c := &fakeClient{}
	if _, err := PostGuarded(context.Background(), c, "o/r", pr, rep, findings.Checked{}, nil); err != nil {
		t.Fatal(err)
	}
	all := postedText(c)
	for _, leak := range []string{"BEGIN", pemBody, "more key lines"} {
		if strings.Contains(all, leak) {
			t.Errorf("the unterminated key block leaked %q:\n%s", leak, all)
		}
	}
	// The cut stops at the end of that text value, so a later value is not eaten.
	for _, keep := range []string{"first entry before-marker ", "second entry stays readable"} {
		if !strings.Contains(all, keep) {
			t.Errorf("lost %q, which is outside the key block:\n%s", keep, all)
		}
	}
}

func TestProseAboutPrivateKeysIsNotRedacted(t *testing.T) {
	const prose = "Rotate the private key, never commit a private key file, and see the PRIVATE KEY section of the runbook."
	rep := report()
	rep.NotChecked = []string{prose}
	f := finding("P2", "key handling")
	f.Contract = prose
	c := &fakeClient{}
	if _, err := PostGuarded(context.Background(), c, "o/r", pr, rep, findings.Checked{Inline: []findings.Finding{f}}, nil); err != nil {
		t.Fatal(err)
	}
	all := postedText(c)
	if strings.Count(all, prose) != 2 {
		t.Errorf("prose that mentions a private key was altered or dropped:\n%s", all)
	}
	if strings.Contains(all, "redacted") {
		t.Errorf("ordinary text was redacted:\n%s", all)
	}
}

// spread puts sep between every character of s.
func spread(s, sep string) string { return strings.Join(strings.Split(s, ""), sep) }

// percentEncode encodes every byte of s as %XX, in upper or lower case hex.
func percentEncode(s string, upper bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		h := hex.EncodeToString([]byte{s[i]})
		if upper {
			h = strings.ToUpper(h)
		}
		b.WriteString("%" + h)
	}
	return b.String()
}
