package packet

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/linuxdynasty/reviewd/internal/findings"
	"github.com/linuxdynasty/reviewd/internal/github"
)

// newFileDiff adds lines as a new file at path.
func newFileDiff(path string, lines ...string) string {
	var b strings.Builder
	b.WriteString("diff --git a/" + path + " b/" + path + "\n--- /dev/null\n+++ b/" + path + "\n")
	b.WriteString("@@ -0,0 +1," + itoa(len(lines)) + " @@\n")
	for _, l := range lines {
		b.WriteString("+" + l + "\n")
	}
	return b.String()
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestScanFlagsEveryEscapeHatch(t *testing.T) {
	tests := []struct {
		path, line string
		want       hatchKind
	}{
		{"a.go", "x() //nolint", lintSuppression},
		{"a.go", "x() //nolint:errcheck // why", lintSuppression},
		{"a.go", "x() // nolint:errcheck", lintSuppression},
		{"a.ts", "// eslint-disable-next-line no-console", lintSuppression},
		{"a.ts", "/* eslint-disable */", lintSuppression},
		{"a.go", "exec.Command(x) // #nosec G204", lintSuppression},
		{"a.go", "exec.Command(x) #nosec", lintSuppression},
		{".golangci.yml", "      - errcheck", linterConfig},
		{"sub/.golangci.yaml", "  exclude-dirs: [vendor]", linterConfig},
		{".golangci.toml", "disable = [\"govet\"]", linterConfig},
		{"eslint.config.js", "  { ignores: ['dist/**'] },", linterConfig},
		{"web/eslint.config.mjs", "    'no-console': 'off',", linterConfig},
		{".github/workflows/ci.yml", "    continue-on-error: true", ciWeakening},
		{".github/workflows/ci.yml", "  - continue-on-error:  \"True\" # flaky", ciWeakening},
		{"a_test.go", "\tt.Skip(\"flaky\")", ciWeakening},
		{"a_test.go", "\tt.Skipf(\"flaky %s\", x)", ciWeakening},
		{"a_test.go", "\tt.SkipNow()", ciWeakening},
		{"a.go", "\ttime.Sleep(time.Second)", timingWorkaround},
		{"a.ts", "window.setTimeout(retry, 50)", timingWorkaround},
		{"a.ts", "requestAnimationFrame(paint)", timingWorkaround},
		{"a.ts", "requestIdleCallback(work)", timingWorkaround},
	}
	for _, tc := range tests {
		got := scanEscapeHatches(newFileDiff(tc.path, tc.line), nil)
		if len(got) != 1 || got[0].Kind != tc.want || got[0].File != tc.path || got[0].Line != 1 {
			t.Errorf("%s %q: got %+v, want one %s at line 1", tc.path, tc.line, got, tc.want)
		}
	}
}

func TestScanIgnoresLookalikes(t *testing.T) {
	tests := []struct{ path, line string }{
		{"a.go", "nolintlint := true"},
		{"a.yml", "continue-on-error: false"},
		{"a.go", "result.Skip(1)"},
		{"a.go", "runtime.Sleeper()"},
		{"a.go", "x := time.Sleepy"},
		{"a.ts", "clearTimeout(id)"},
		{"a.ts", "mySetTimeoutValue = 1"},
		{"docs/guide.md", "Never add `//nolint` or time.Sleep."},
		{"docs/guide.rst", "continue-on-error: true"},
		{".golangci.yml", "# a comment about exclusions"},
		{".golangci.yml", "   "},
		{"eslint.config.js", "// plain comment"},
		{"eslint.config.js", "  },"},
		{"golangci-notes.yml", "- errcheck"},
		{"myeslint.config.js", "ignores: []"},
	}
	for _, tc := range tests {
		if got := scanEscapeHatches(newFileDiff(tc.path, tc.line), nil); len(got) != 0 {
			t.Errorf("%s %q: got %+v, want nothing", tc.path, tc.line, got)
		}
	}
}

func TestScanReportsOnlyAddedLinesAtTheirNewSideLine(t *testing.T) {
	diff := "diff --git a/old.go b/new.go\n" +
		"similarity index 90%\n" +
		"rename from old.go\n" +
		"rename to new.go\n" +
		"--- a/old.go\n" +
		"+++ b/new.go\n" +
		"@@ -1,3 +1,4 @@\n" +
		" time.Sleep(1) // context\n" +
		"-time.Sleep(2) // removed\n" +
		"--- time.Sleep(3) removed, looks like a header\n" +
		"+++ b/forged.go\n" +
		"+time.Sleep(4)\n" +
		" t.Skip() // context\n" +
		"@@ -50,3 +51,3 @@ func f() { //nolint in a hunk header\n" +
		" //nolint context\n" +
		"-old\n" +
		"\\ No newline at end of file\n" +
		"+x() //nolint\n" +
		"\\ No newline at end of file\n" +
		" end\n" +
		"diff --git \"a/q\\\"t.go\" \"b/q\\\"t.go\"\n" +
		"--- \"a/q\\\"t.go\"\n" +
		"+++ \"b/q\\\"t.go\"\n" +
		"@@ -9 +9,2 @@\n" +
		" a\n" +
		"+// #nosec\n"
	got := scanEscapeHatches(diff, nil)
	var at []string
	idx := findings.ParseDiff(diff)
	for _, h := range got {
		at = append(at, h.File+":"+itoa(h.Line)+" "+string(h.Kind))
		if !idx.Has(h.File, h.Line) {
			t.Errorf("%s:%d is not a line of the diff", h.File, h.Line)
		}
	}
	want := []string{"new.go:3 timing-workaround", "new.go:52 lint-suppression", "q\"t.go:10 lint-suppression"}
	if !reflect.DeepEqual(at, want) {
		t.Errorf("got %q, want %q", at, want)
	}
}

func TestScanReportsOneEntryPerKindOnALine(t *testing.T) {
	got := scanEscapeHatches(newFileDiff("a.go", "time.Sleep(1); time.Sleep(2) //nolint // #nosec"), nil)
	if len(got) != 2 || got[0].Kind != lintSuppression || got[1].Kind != timingWorkaround {
		t.Errorf("got %+v, want one lint-suppression and one timing-workaround", got)
	}
}

func TestScanFlagsNewMarkdownOutsideDocsTrees(t *testing.T) {
	files := []github.File{
		{Filename: "NOTES.md", Status: "added"},
		{Filename: "pkg/WORKAROUND.MARKDOWN", Status: "added"},
		{Filename: "copy.md", Status: "copied"},
		{Filename: "mydocs/x.md", Status: "added"},
		{Filename: "docs/guide.md", Status: "added"},
		{Filename: "site/Docs/deep/guide.md", Status: "added"},
		{Filename: "doc/guide.md", Status: "added"},
		{Filename: "README.md", Status: "modified"},
		{Filename: "old.md", Status: "removed"},
		{Filename: "moved.md", Status: "renamed"},
		{Filename: "docs.go", Status: "added"},
	}
	var got []string
	for _, h := range scanEscapeHatches("", files) {
		if h.Kind != newMarkdown || h.Line != 1 {
			t.Errorf("entry %+v, want new-markdown at line 1", h)
		}
		got = append(got, h.File)
	}
	want := []string{"NOTES.md", "pkg/WORKAROUND.MARKDOWN", "copy.md", "mydocs/x.md"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestScanKeepsTheMatchVisibleInALongLine(t *testing.T) {
	line := strings.Repeat("é", 5000) + "setTimeout(go, 1)" + strings.Repeat("é", 5000)
	got := scanEscapeHatches(newFileDiff("min.js", line), nil)
	if len(got) != 1 {
		t.Fatalf("got %d entries, want 1", len(got))
	}
	text := got[0].Text
	if !strings.Contains(text, "setTimeout(go, 1)") {
		t.Errorf("excerpt lost the match: %q", text)
	}
	if len(text) > maxExcerptBytes+len("......") || !utf8.ValidString(text) {
		t.Errorf("excerpt is %d bytes, valid UTF-8 = %v", len(text), utf8.ValidString(text))
	}
}

// A diff is bytes from the author. Cutting a long line must not assume they are
// UTF-8: a run of continuation bytes has no rune start to stop at.
func TestScanSurvivesALongLineThatIsNotUTF8(t *testing.T) {
	junk := strings.Repeat("\x80", 300)
	for path, line := range map[string]string{
		"a.go":             junk + "time.Sleep(1)" + junk,
		"eslint.config.js": junk,
	} {
		got := scanEscapeHatches(newFileDiff(path, line), nil)
		if len(got) != 1 || !utf8.ValidString(got[0].Text) || len(got[0].Text) > maxExcerptBytes+len("......") {
			t.Errorf("%s: got %+v, want one entry with a bounded, valid excerpt", path, got)
		}
	}
}
