package findings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
)

// FuzzParseAll holds the strict report parser to its doc comment: an accepted
// output is one to maxReports complete report objects and nothing else, each
// with a verdict, and the result is the last one on its own.
func FuzzParseAll(f *testing.F) {
	const one = `{"verdict":"ok"}`
	for _, seed := range []string{
		one,
		one + "\n" + `{"verdict":"revised","findings":[{"severity":"P1","file":"a.go","line":1}]}`,
		`{"verdict":"a","summary":["s"],"not_checked":[],"proof":[{"requirement":"r"}]} ` + one,
		strings.Repeat(one, maxReports),
		strings.Repeat(one, maxReports+1),
		one + " trailing",
		"leading " + one,
		`{"verdict":"ok","extra":1}`,
		`{"verdict":""}`,
		one + ` {}`,
		"null",
		"[" + one + "]",
		"",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		got, n, err := ParseAll(raw)
		single, perr := Parse(raw)
		if (err == nil) != (perr == nil) || !reflect.DeepEqual(got, single) {
			t.Fatalf("Parse and ParseAll disagree: %v and %v", perr, err)
		}
		if err != nil {
			if n != 0 || !reflect.DeepEqual(got, Report{}) {
				t.Fatalf("a rejected output returned %d reports and %+v", n, got)
			}
			return
		}
		if len(raw) > MaxReportBytes || n < 1 || n > maxReports {
			t.Fatalf("accepted %d bytes holding %d reports", len(raw), n)
		}

		// Split the output independently of ParseAll.
		var values []json.RawMessage
		dec := json.NewDecoder(bytes.NewReader(raw))
		for {
			var v json.RawMessage
			if err := dec.Decode(&v); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				t.Fatalf("accepted output holds text that is not JSON: %v", err)
			}
			values = append(values, v)
		}
		if len(values) != n {
			t.Fatalf("ParseAll counted %d reports, the output holds %d values", n, len(values))
		}
		var last Report
		for _, v := range values {
			if len(v) == 0 || v[0] != '{' {
				t.Fatalf("accepted a value that is not an object: %s", v)
			}
			var r Report
			strict := json.NewDecoder(bytes.NewReader(v))
			strict.DisallowUnknownFields()
			if err := strict.Decode(&r); err != nil || r.Verdict == "" {
				t.Fatalf("accepted an invalid report %s: %v", v, err)
			}
			last = r
		}
		if !reflect.DeepEqual(got, last) {
			t.Fatalf("result %+v is not the last report alone %+v", got, last)
		}

		// Any other text after the reports is an error.
		for _, junk := range []string{" x", "]", "}", "{", `"`} {
			if _, _, err := ParseAll(append(append([]byte(nil), raw...), junk...)); err == nil {
				t.Fatalf("accepted the output with %q appended", junk)
			}
		}
	})
}

// diffContents are line bodies that look like diff syntax once a marker is put
// in front of them.
var diffContents = []string{"x", "", "-- a/x", "++ b/other", "@@ -1 +1 @@", "diff --git a/x b/x", `\ x`, "é\t\""}

// quotePath writes name as git does in a "+++ " header: C-style quoted when it
// holds a quote, a backslash, a control character or a non-ASCII byte, and
// followed by a tab when it is unquoted and holds a space.
func quotePath(name string) string {
	var b strings.Builder
	quoted := false
	for _, c := range []byte("b/" + name) {
		if i := strings.IndexByte("\a\b\t\n\v\f\r", c); i >= 0 {
			b.WriteByte('\\')
			b.WriteByte("abtnvfr"[i])
			quoted = true
		} else if c == '"' || c == '\\' {
			b.WriteByte('\\')
			b.WriteByte(c)
			quoted = true
		} else if c < 0x20 || c >= 0x7f {
			fmt.Fprintf(&b, "\\%03o", c)
			quoted = true
		} else {
			b.WriteByte(c)
		}
	}
	switch {
	case quoted:
		return `"` + b.String() + `"`
	case strings.Contains(name, " "):
		return b.String() + "\t"
	}
	return b.String()
}

// writeHunk appends one hunk starting at new-side line start, built from ops,
// and records in want the new-side lines it holds. It returns the line after
// the hunk.
func writeHunk(diff *strings.Builder, want DiffIndex, file string, start int, ops []byte) int {
	var body strings.Builder
	oldN, newN := 0, 0
	for _, op := range ops {
		marker := " +-"[op%3]
		if marker != '+' {
			oldN++
		}
		if marker != '-' {
			want.add(file, start+newN)
			newN++
		}
		body.WriteByte(marker)
		body.WriteString(diffContents[int(op/3)%len(diffContents)])
		body.WriteByte('\n')
		if op >= 240 {
			body.WriteString("\\ No newline at end of file\n")
		}
	}
	span := func(from, n int) string {
		if n == 1 {
			return fmt.Sprint(from)
		}
		return fmt.Sprintf("%d,%d", from, n)
	}
	fmt.Fprintf(diff, "@@ -%s +%s @@ func f()\n%s", span(1, oldN), span(start, newN), body.String())
	return start + newN
}

// FuzzParseDiff checks arbitrary text for bounded output, and builds a
// well-formed diff from the other arguments whose indexed lines are known.
func FuzzParseDiff(f *testing.F) {
	f.Add("diff --git a/f b/f\n+++ b/f\n@@ -1 +1,2 @@\n a\n+b\n", "dir/f.go", uint16(1), []byte{0, 1, 2})
	f.Add("+++ \"b/\\", "sp ace.go", uint16(40), []byte{1, 4, 7, 10, 13, 16, 19, 22, 241})
	f.Add("@@ -1,99999999999999999999 +9223372036854775807,2 @@\n+a\n+b", "q\"uo\\te\né.go", uint16(7), []byte{2, 1, 0, 2, 1, 0})
	f.Add("+++ \"\"\n@@ -0,0 +1 @@\n+a", "second.go", uint16(0), []byte{})
	// An op of 240 or more writes "\ No newline at end of file" after its line.
	// Here a removed line gets one, and the hunk goes on to end with an added
	// line that reads "+++ b/other": counting the marker as a line of the hunk
	// would leave that line outside it, where it names another file.
	f.Add("", "mid.go", uint16(3), []byte{242, 1, 10, 1, 0, 0})
	f.Fuzz(func(t *testing.T, raw, name string, start uint16, ops []byte) {
		entries := 0
		for file, lines := range ParseDiff(raw) {
			if file == "" || len(lines) == 0 {
				t.Fatalf("indexed file %q with %d lines", file, len(lines))
			}
			entries += len(lines)
		}
		if limit := strings.Count(raw, "\n") + 1; entries > limit {
			t.Fatalf("indexed %d lines from %d lines of input", entries, limit)
		}

		if name == "" || strings.ContainsRune(name, 0) {
			return // git has no such file names
		}
		var diff strings.Builder
		want := DiffIndex{}
		fmt.Fprintf(&diff, "diff --git a/x b/x\n--- a/x\n+++ %s\n", quotePath(name))
		half := len(ops) / 2
		next := writeHunk(&diff, want, name, int(start)+1, ops[:half])
		writeHunk(&diff, want, name, next+10, ops[half:])
		diff.WriteString("diff --git a/second.go b/second.go\n--- a/second.go\n+++ b/second.go\n")
		writeHunk(&diff, want, "second.go", 100000, []byte{1})

		if got := ParseDiff(diff.String()); !reflect.DeepEqual(got, want) {
			t.Fatalf("ParseDiff(%q) = %v, want %v", diff.String(), got, want)
		}
	})
}
