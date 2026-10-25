package poster

import (
	"encoding/base64"
	"encoding/hex"
	"html"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/linuxdynasty/reviewd/internal/findings"
)

// fragmentLen is how many consecutive letters and digits of a secret, in any of
// its forms, count as a leak on their own. A reader who gets two or more runs of
// this length can rebuild the secret, whatever order or markup they come in, so
// the check does not depend on the pieces sitting next to each other. Eight
// characters of a random token are about 47 bits, so ordinary text does not
// contain them by chance. Pieces shorter than this are not found on their own;
// they are found only when they sit together, in order or reversed.
const fragmentLen = 8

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
	// fragments are every fragmentLen-long run of each squashed form, and of each
	// squashed form reversed.
	fragments map[string]struct{}
}

// needleCache holds built needles by secret, because the log guard asks for
// them on every record.
var (
	needleMu    sync.Mutex
	needleCache = map[string]*leakNeedles{}
)

// maxCachedNeedles bounds needleCache; a daemon has one secret.
const maxCachedNeedles = 32

// newLeakNeedles returns the needle forms for secrets, built once. It returns
// nil when there is nothing to look for.
func newLeakNeedles(secrets []string) *leakNeedles {
	key := strings.Join(secrets, "\x00")
	needleMu.Lock()
	defer needleMu.Unlock()
	if n, ok := needleCache[key]; ok {
		return n
	}
	n := buildLeakNeedles(secrets)
	if len(needleCache) >= maxCachedNeedles {
		clear(needleCache)
	}
	needleCache[key] = n
	return n
}

func buildLeakNeedles(secrets []string) *leakNeedles {
	direct, squashed := map[string]bool{}, map[string]bool{}
	n := &leakNeedles{fragments: map[string]struct{}{}}
	for _, s := range secrets {
		if s == "" {
			continue
		}
		align, list := secretForms(s)
		for _, f := range align {
			if q := foldedSquash(f); q != "" && !squashed[q] {
				squashed[q] = true
				n.squashed = append(n.squashed, q)
			}
		}
		for _, f := range list {
			if !direct[f] {
				direct[f] = true
				n.direct = append(n.direct, f)
			}
			if q := foldedSquash(f); q != "" && !squashed[q] {
				squashed[q] = true
				n.squashed = append(n.squashed, q)
			}
		}
		addSecretFragments(n.fragments, s)
	}
	if len(n.direct) == 0 {
		return nil
	}
	return n
}

// secretForms returns the forms of s the guard looks for: align are the base64
// forms of s at each alignment inside a larger base64 text, which are matched
// only with separators removed; list are the byte-for-byte forms (the secret
// itself, its base64 form as git sends it, hex in both cases, and
// percent-encoding). The order depends only on the length of s, so the forms of
// two secrets of one length line up.
func secretForms(s string) (align, list []string) {
	hexLower := hex.EncodeToString([]byte(s))
	return base64Alignments(s), []string{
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
	}
}

// minVaried is how many characters of a fragment must differ from the same
// fragment of another secret of the same kind. A token's prefix (ghp_,
// github_pat_), the fixed "x-access-token:" header of git's credential form, and
// their hex and base64 forms are the same for every token and are not secret;
// a fragment made of them would flag any text that talks about tokens. With four
// varying characters, ordinary text matches a fragment about once in 15 million
// mentions of the prefix.
const minVaried = 4

// tokenPrefixes are the prefixes GitHub puts on tokens, longest first.
var tokenPrefixes = []string{"github_pat_", "ghp_", "gho_", "ghu_", "ghs_", "ghr_"}

// sibling returns a secret of the same kind and length as s with every
// character after the known prefix changed to another of its class.
func sibling(s string) string {
	keep := 0
	for _, p := range tokenPrefixes {
		if strings.HasPrefix(s, p) {
			keep = len(p)
			break
		}
	}
	b := []byte(s)
	for i := keep; i < len(b); i++ {
		switch c := b[i]; {
		case c >= '0' && c <= '9':
			b[i] = '0' + (c-'0'+1)%10
		case c >= 'a' && c <= 'z':
			b[i] = 'a' + (c-'a'+1)%26
		case c >= 'A' && c <= 'Z':
			b[i] = 'A' + (c-'A'+1)%26
		}
	}
	return string(b)
}

// addSecretFragments adds to set every fragmentLen-long run of each squashed form
// of s, and of each squashed form reversed, that has at least minVaried
// characters unlike the same run of a sibling secret.
func addSecretFragments(set map[string]struct{}, s string) {
	a1, l1 := secretForms(s)
	a2, l2 := secretForms(sibling(s))
	forms1, forms2 := append(a1, l1...), append(a2, l2...)
	for i, f := range forms1 {
		q, qs := foldedSquash(f), foldedSquash(forms2[i])
		addVariedFragments(set, q, qs)
		addVariedFragments(set, reverseString(q), reverseString(qs))
	}
}

func addVariedFragments(set map[string]struct{}, q, qs string) {
	if len(q) != len(qs) || len(q) <= fragmentLen {
		set[q] = struct{}{} // too short to compare: keep it whole
		return
	}
	for i := 0; i+fragmentLen <= len(q); i++ {
		if varied(q[i:i+fragmentLen], qs[i:i+fragmentLen]) >= minVaried {
			set[q[i:i+fragmentLen]] = struct{}{}
		}
	}
}

// varied counts the positions at which a and b, of equal length, differ.
func varied(a, b string) int {
	n := 0
	for i := range a {
		if a[i] != b[i] {
			n++
		}
	}
	return n
}

func reverseString(s string) string {
	b := []byte(s)
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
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

// foldedSquash is what the guard compares: s with Unicode tag characters
// mapped to ASCII, compatibility forms folded and combining marks separated
// (NFKD, which turns "Z" plus a combining acute back into "Z" and a mark that
// squash drops; NFKC would compose them into one non-ASCII letter that squash
// drops whole), then reduced to lower-case letters and digits. Case is dropped
// because a reader can restore it, and it costs about one bit a character.
func foldedSquash(s string) string {
	return strings.ToLower(squash(norm.NFKD.String(foldTags(s))))
}

// foldTags maps the Unicode tag block (U+E0020 to U+E007E), which GitHub shows
// as the ASCII text it mirrors, to that text. The rest of the block is not a
// letter or digit, so squash drops it.
func foldTags(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return r >= 0xE0000 && r <= 0xE007F }) {
		return s
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 0xE0020 && r <= 0xE007E:
			return r - 0xE0000
		}
		return r
	}, s)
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

// in reports whether text contains any needle form, or a fragment of one. The
// text is checked as it is and with its HTML entities and JSON escapes decoded,
// because what GitHub renders and what a reader copies is the decoded form.
func (n *leakNeedles) in(text string) bool {
	for _, v := range decodedForms(text) {
		for _, d := range n.direct {
			if strings.Contains(v, d) {
				return true
			}
		}
		sq := foldedSquash(v)
		for _, d := range n.squashed {
			if strings.Contains(sq, d) {
				return true
			}
		}
		for i := 0; i+fragmentLen <= len(sq); i++ {
			if _, ok := n.fragments[sq[i:i+fragmentLen]]; ok {
				return true
			}
		}
	}
	return false
}

// decodedForms returns text, then text with its JSON escapes decoded and then
// its HTML entities, and text with its entities decoded and then its escapes.
// Each composite also covers the single decoding, since a decoder leaves text
// without that kind of escape as it is. A form equal to the text is left out.
func decodedForms(text string) []string {
	forms := []string{text}
	first := html.UnescapeString(jsonUnescape(text))
	for _, f := range []string{first, jsonUnescape(html.UnescapeString(text)), percentDecode(first)} {
		seen := false
		for _, have := range forms {
			seen = seen || f == have
		}
		if !seen {
			forms = append(forms, f)
		}
	}
	return forms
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

// LeaksText reports whether text contains any secret in any of the forms the
// posting guard looks for. Use it on engine-controlled text that is logged or
// returned and so never reaches the guard on its way out.
func LeaksText(text string, secrets []string) bool {
	n := newLeakNeedles(secrets)
	return n != nil && n.in(text)
}

// LeaksTexts reports whether any one of texts, or all of them read together,
// holds a secret. Use it for texts that end up in the same place, such as
// several fields of one log entry. Each text is checked alone, which finds any
// piece of fragmentLen characters or more in any order, and the texts are also
// checked joined in the order given and in reverse, which finds shorter pieces
// that sit next to each other.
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
	reversed := make([]string, len(texts))
	for i, t := range texts {
		reversed[len(texts)-1-i] = t
	}
	return n.in(strings.Join(texts, "\n")) || n.in(strings.Join(reversed, "\n"))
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
