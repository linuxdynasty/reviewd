package findings

import "testing"

func TestGitQuoteLeavesPlainPathsAlone(t *testing.T) {
	for _, p := range []string{"", "a.go", "b/new name.go", "x{}[]@+-~.txt"} {
		if got := GitQuote(p); got != p {
			t.Errorf("GitQuote(%q) = %q, want it unchanged", p, got)
		}
	}
}

func TestGitQuoteWritesWhatGitWrites(t *testing.T) {
	for in, want := range map[string]string{
		"a\nb":         `"a\nb"`,
		"q\"u\\o":      `"q\"u\\o"`,
		"\a\b\f\r\t\v": `"\a\b\f\r\t\v"`,
		"café":         `"caf\303\251"`,
		"\x00\x1b\x7f": `"\000\033\177"`,
	} {
		if got := GitQuote(in); got != want {
			t.Errorf("GitQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

// Whatever byte a path holds, the quoted form is one line of printable ASCII
// that gitUnquote reads back.
func TestGitQuoteRoundTripsEveryByte(t *testing.T) {
	for c := 0; c < 256; c++ {
		in := "a" + string([]byte{byte(c)}) + "7z"
		q := GitQuote(in)
		for i := 0; i < len(q); i++ {
			if q[i] < 0x20 || q[i] > 0x7e {
				t.Fatalf("byte %#x: GitQuote left %#x in %q", c, q[i], q)
			}
		}
		if q == in {
			if c == '"' || c == '\\' {
				t.Errorf("byte %#x was not quoted", c)
			}
			continue
		}
		if got, ok := gitUnquote(q); !ok || got != in {
			t.Errorf("byte %#x: gitUnquote(%s) = %q, %v, want %q", c, q, got, ok, in)
		}
	}
}
