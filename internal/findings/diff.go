// Package findings defines what a reviewer engine must return, checks each
// finding against the pull request before anything is posted, and renders the
// accepted ones as GitHub review text.
package findings

import (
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
	var file string
	var remOld, remNew, newLine int
	for _, line := range strings.Split(diff, "\n") {
		if remOld > 0 || remNew > 0 {
			switch {
			case strings.HasPrefix(line, "\\"):
			case strings.HasPrefix(line, "+"):
				idx.add(file, newLine)
				newLine++
				remNew--
			case strings.HasPrefix(line, "-"):
				remOld--
			default: // context; an editor may have stripped its single space
				idx.add(file, newLine)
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
		default:
			m := hunkHeader.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			remOld = count(m[1])
			remNew = count(m[3])
			newLine, _ = strconv.Atoi(m[2])
		}
	}
	return idx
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

// newPath extracts the file from a "+++ " header value. A deleted file's
// header names /dev/null, but its hunks add no new-side lines, so nothing is
// indexed under it.
func newPath(v string) string {
	return strings.TrimPrefix(strings.TrimRight(v, "\t"), "b/")
}
