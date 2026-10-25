package poster

import (
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

// leakNeedles holds every form of the known secrets that the guard refuses.
type leakNeedles struct {
	// direct are byte-for-byte forms: the secret itself, its base64 form as git
	// sends it, hex in both cases, and percent-encoding in both cases.
	direct []string
	// squashed are the same forms with separators removed. They are matched
	// against engine text with its separators removed too, which catches a secret
	// spread out with spaces, hyphens, dots, underscores, or control characters
	// (reviewd drops control characters before posting, so a secret split by them
	// would be posted whole).
	squashed []string
}

// newLeakNeedles builds the needle forms for secrets once. It returns nil when
// there is nothing to look for.
func newLeakNeedles(secrets []string) *leakNeedles {
	direct, squashed := map[string]bool{}, map[string]bool{}
	n := &leakNeedles{}
	for _, s := range secrets {
		if s == "" {
			continue
		}
		for _, f := range base64Alignments(s) {
			if q := squash(f); q != "" && !squashed[q] {
				squashed[q] = true
				n.squashed = append(n.squashed, q)
			}
		}
		hexLower := hex.EncodeToString([]byte(s))
		for _, f := range []string{
			s,
			base64.StdEncoding.EncodeToString([]byte("x-access-token:" + s)),
			base64.RawStdEncoding.EncodeToString([]byte("x-access-token:" + s)),
			base64.URLEncoding.EncodeToString([]byte("x-access-token:" + s)),
			base64.RawURLEncoding.EncodeToString([]byte("x-access-token:" + s)),
			base64.StdEncoding.EncodeToString([]byte(s)),
			base64.RawStdEncoding.EncodeToString([]byte(s)),
			base64.URLEncoding.EncodeToString([]byte(s)),
			base64.RawURLEncoding.EncodeToString([]byte(s)),
			hexLower,
			strings.ToUpper(hexLower),
			percentEncodeAll([]byte(s), false),
			percentEncodeAll([]byte(s), true),
			url.QueryEscape(s),
			url.PathEscape(s),
		} {
			if !direct[f] {
				direct[f] = true
				n.direct = append(n.direct, f)
			}
			if q := squash(f); q != "" && !squashed[q] {
				squashed[q] = true
				n.squashed = append(n.squashed, q)
			}
		}
	}
	if len(n.direct) == 0 {
		return nil
	}
	return n
}

// percentEncodeAll encodes every byte as %XX, which is what an encoder that
// does not special-case unreserved characters produces.
func percentEncodeAll(raw []byte, upper bool) string {
	digits := "0123456789abcdef"
	if upper {
		digits = "0123456789ABCDEF"
	}
	var b strings.Builder
	b.Grow(len(raw) * 3)
	for _, c := range raw {
		b.WriteByte('%')
		b.WriteByte(digits[c>>4])
		b.WriteByte(digits[c&0x0f])
	}
	return b.String()
}

// squash keeps only the ASCII letters and digits of s. An engine can put almost
// anything between a secret's characters: spaces, hyphens, dots, underscores,
// control and format characters, combining marks, variation selectors, blank
// Hangul or Braille cells, backticks. A list of separators to drop is always one
// short, so the comparison goes the other way and keeps only what a token is
// made of, on both sides.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// in reports whether text contains any needle form.
func (n *leakNeedles) in(text string) bool {
	for _, d := range n.direct {
		if strings.Contains(text, d) {
			return true
		}
	}
	sq := squash(text)
	for _, d := range n.squashed {
		if strings.Contains(sq, d) {
			return true
		}
	}
	return false
}

// LeaksText reports whether text contains any secret in any of the forms the
// posting guard looks for. Use it on engine-controlled text that is logged or
// returned and so never reaches the guard on its way out.
func LeaksText(text string, secrets []string) bool {
	n := newLeakNeedles(secrets)
	return n != nil && n.in(text)
}

// maxJoinedTexts bounds how many texts LeaksTexts joins in every order: 6 texts
// are 720 orderings.
const maxJoinedTexts = 6

// LeaksTexts reports whether any one of texts, or any ordering of them joined
// into one string, holds a secret. Use it for texts that end up in the same
// place, such as several fields of one log entry: a reader can put them side by
// side in any order, so a secret split across two of them is whole. Past
// maxJoinedTexts it checks the texts joined in the order given.
func LeaksTexts(texts []string, secrets []string) bool {
	n := newLeakNeedles(secrets)
	if n == nil {
		return false
	}
	for _, t := range texts {
		if n.in(t) {
			return true
		}
	}
	if len(texts) < 2 {
		return false
	}
	if len(texts) > maxJoinedTexts {
		reversed := make([]string, len(texts))
		for i, t := range texts {
			reversed[len(texts)-1-i] = t
		}
		return n.in(strings.Join(texts, "\n")) || n.in(strings.Join(reversed, "\n"))
	}
	return anyOrderLeaks(n, append([]string(nil), texts...), 0)
}

// anyOrderLeaks permutes texts in place and reports whether any ordering,
// joined, holds a secret.
func anyOrderLeaks(n *leakNeedles, texts []string, from int) bool {
	if from == len(texts) {
		return n.in(strings.Join(texts, "\n"))
	}
	for i := from; i < len(texts); i++ {
		texts[from], texts[i] = texts[i], texts[from]
		if anyOrderLeaks(n, texts, from+1) {
			return true
		}
		texts[from], texts[i] = texts[i], texts[from]
	}
	return false
}

// leaksAny reports whether any engine-provided text contains a secret in any of
// the forms in leakNeedles. It does nothing when there are no secrets.
func leaksAny(rep findings.Report, chk findings.Checked, secrets []string) bool {
	needles := newLeakNeedles(secrets)
	if needles == nil {
		return false
	}
	texts := append([]string{rep.Verdict, rep.ProofTier}, rep.Summary...)
	texts = append(texts, rep.NotChecked...)
	all := append(append([]findings.Finding(nil), chk.Inline...), chk.BodyOnly...)
	for _, r := range chk.Rejected {
		all = append(all, r.Finding)
		// The reason names the field that was wrong, and a wrong field can be
		// the credential itself.
		texts = append(texts, r.Reason)
	}
	for _, f := range all {
		texts = append(texts, f.Severity, f.Confidence, f.Class, f.Title, f.File, f.Quote, f.Contract, f.Verification, f.Fix)
	}
	for _, t := range texts {
		if needles.in(t) {
			return true
		}
	}
	// Fields that sit next to each other in the posted body read as one string, so
	// a secret split across two bullets is whole there. Check them joined too.
	return needles.in(strings.Join(texts, "\n"))
}

// base64Alignments returns pieces of the base64 of s that stay the same whatever
// bytes come before or after it. Base64 works on groups of three bytes, so the
// text of s encodes differently depending on how many bytes precede it modulo
// three, and the first and last characters depend on their neighbours. For each
// of the three alignments it encodes s behind filler and keeps the characters
// that only s decides: that catches a token behind a prefix such as "Bearer " or
// "GITHUB_TOKEN=" and in front of any suffix.
func base64Alignments(s string) []string {
	// Characters of the encoding that the filler can change: none at alignment
	// 0, the first two at 1, the first three at 2.
	lead := [3]int{0, 2, 3}
	var out []string
	for k := 0; k < 3; k++ {
		enc := base64.RawStdEncoding.EncodeToString([]byte(strings.Repeat("A", k) + s))
		// The last group is shared with whatever follows s.
		if len(enc) < lead[k]+2+16 {
			continue
		}
		out = append(out, enc[lead[k]:len(enc)-2])
	}
	return out
}
