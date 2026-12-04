package packet

import "strings"

// escapedBacktick is how a backtick in a name is written: it is printable, and
// unescaped it would close the code span around the name.
const escapedBacktick = `\x60`

// backtickNote tells the reviewer how to read an escaped name, so a finding can
// still cite the real path.
const backtickNote = "`\\x60` in a name below stands for a backtick. Cite the real path, as the checkout and diff.patch spell it.\n\n"

// safeName makes an untrusted name safe to print: no character of it can start
// a line, reorder one, or end a code span. Any other name, which includes every
// ordinary path, comes back unchanged. The result is for display only; paths
// are matched and validated by their real names.
func safeName(s string) string {
	return strings.ReplaceAll(oneLine(s), "`", escapedBacktick)
}

// quotedName is safeName inside double quotes, with the name's own quotes and
// backslashes escaped, so a check called "race: success; x" cannot read as a
// result followed by another entry.
func quotedName(s string) string {
	// Before safeName, whose own backslashes must stay single.
	var parts []string
	for _, part := range strings.Split(s, `\`) {
		parts = append(parts, strings.ReplaceAll(safeName(part), `"`, `\"`))
	}
	return `"` + strings.Join(parts, `\\`) + `"`
}
