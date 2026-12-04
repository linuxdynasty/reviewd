// Package findings defines what a reviewer engine must return, checks each
// finding against the pull request before anything is posted, and renders the
// accepted ones as GitHub review text.
package findings

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// DiffIndex records, per file, which new-side line numbers appear in a unified
// diff. GitHub accepts an inline review comment only on such a line.
type DiffIndex map[string]map[int]bool

// Has reports whether file's line is part of the diff on the new side.
func (d DiffIndex) Has(file string, line int) bool {
	return d[file][line]
}

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// ParseDiff indexes a unified diff. Hunk line counts decide where a hunk ends,
// so a removed line that itself starts with "-- " is not mistaken for a file
// header. Deleted and binary files have no new side and are not indexed.
func ParseDiff(diff string) DiffIndex {
	idx := DiffIndex{}
	walkNewSide(diff, func(file string, line int, _ string, _ bool) {
		idx.add(file, line)
	})
	return idx
}

// AddedLine is one line a unified diff adds, at its new-side position.
type AddedLine struct {
	File string
	Line int
	// Text is the line without its leading "+".
	Text string
}

// AddedLines returns the lines diff adds, in diff order. Context and removed
// lines are not returned. It reads hunks the way ParseDiff does, so every
// result is a line ParseDiff indexes.
func AddedLines(diff string) []AddedLine {
	var out []AddedLine
	walkNewSide(diff, func(file string, line int, text string, added bool) {
		if added && file != "" {
			out = append(out, AddedLine{File: file, Line: line, Text: text})
		}
	})
	return out
}

// walkNewSide calls visit for every new-side line of a unified diff. added is
// true for a "+" line and false for a context line.
func walkNewSide(diff string, visit func(file string, line int, text string, added bool)) {
	var file string
	var remOld, remNew, newLine int
	for _, line := range strings.Split(diff, "\n") {
		if remOld > 0 || remNew > 0 {
			switch {
			case strings.HasPrefix(line, "\\"):
			case strings.HasPrefix(line, "+"):
				visit(file, newLine, line[1:], true)
				newLine++
				remNew--
			case strings.HasPrefix(line, "-"):
				remOld--
			default: // context; an editor may have stripped its single space
				visit(file, newLine, strings.TrimPrefix(line, " "), false)
				newLine++
				remOld--
				remNew--
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "+++ "):
			file = newPath(strings.TrimPrefix(line, "+++ "))
		case strings.HasPrefix(line, "diff --git "):
			file = ""
		case strings.HasPrefix(line, "@@ "):
			m := hunkHeader.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			remOld = count(m[1])
			remNew = count(m[3])
			newLine, _ = strconv.Atoi(m[2])
		}
	}
}

func (d DiffIndex) add(file string, line int) {
	if file == "" {
		return
	}
	if d[file] == nil {
		d[file] = map[int]bool{}
	}
	d[file][line] = true
}

// count parses an optional hunk length; an absent length means 1.
func count(s string) int {
	if s == "" {
		return 1
	}
	n, _ := strconv.Atoi(s)
	return n
}

// newPath extracts the file from a "+++ " header value. Git writes a name with
// special characters (non-ASCII, tab, quote, newline) as a C-style quoted
// string, which is decoded here so the index is keyed by the real name. A
// deleted file's header names /dev/null, but its hunks add no new-side lines,
// so nothing is indexed under it.
func newPath(v string) string {
	v = strings.TrimRight(v, "\t")
	if strings.HasPrefix(v, `"`) {
		if u, ok := gitUnquote(v); ok {
			v = u
		}
	}
	return strings.TrimPrefix(v, "b/")
}

// gitEscapes are the bytes git writes as a letter after a backslash.
const gitEscapes = "\a\b\f\n\r\t\v\\\""

// GitQuote returns path as git writes it in a diff header: unchanged when it is
// printable ASCII with no quote or backslash, otherwise a C-style quoted string
// on one line. Anything that puts a path into diff text must use it, or the
// path's author can forge headers and hunks.
func GitQuote(path string) string {
	var b strings.Builder
	quoted := false
	for i := 0; i < len(path); i++ {
		c := path[i]
		switch at := strings.IndexByte(gitEscapes, c); {
		case at >= 0:
			b.WriteByte('\\')
			b.WriteByte(`abfnrtv\"`[at])
		case c < 0x20 || c > 0x7e:
			fmt.Fprintf(&b, `\%03o`, c)
		default:
			b.WriteByte(c)
			continue
		}
		quoted = true
	}
	if !quoted {
		return path
	}
	return `"` + b.String() + `"`
}

// gitUnquote decodes git's C-style quoting: the surrounding quotes, the escapes
// \a \b \f \n \r \t \v \\ \" and three-digit octal bytes.
func gitUnquote(q string) (string, bool) {
	if len(q) < 2 || q[0] != '"' || q[len(q)-1] != '"' {
		return "", false
	}
	in := q[1 : len(q)-1]
	out := make([]byte, 0, len(in))
	for i := 0; i < len(in); i++ {
		c := in[i]
		if c != '\\' {
			out = append(out, c)
			continue
		}
		i++
		if i >= len(in) {
			return "", false
		}
		switch e := in[i]; e {
		case 'a':
			out = append(out, '\a')
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'v':
			out = append(out, '\v')
		case '\\', '"':
			out = append(out, e)
		case '0', '1', '2', '3':
			if i+2 >= len(in) {
				return "", false
			}
			n, err := strconv.ParseUint(in[i:i+3], 8, 8)
			if err != nil {
				return "", false
			}
			out = append(out, byte(n))
			i += 2
		default:
			return "", false
		}
	}
	return string(out), true
}
