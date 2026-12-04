package proofreq

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
)

// maxGlobBytes bounds one path pattern.
const maxGlobBytes = 256

// glob is a compiled path pattern. Patterns are slash-separated and anchored
// at the repository root. A "**" segment matches zero or more whole path
// segments; every other segment is a path.Match pattern, so "*" and "?" never
// cross a slash. Matching is case-sensitive, like git paths.
type glob struct {
	segs []string
}

// compileGlob validates pattern and compiles it. It rejects anything that
// could be read more than one way: an absolute or parent-relative path, an
// empty segment, a "**" glued to other characters, or a malformed class.
func compileGlob(pattern string) (glob, error) {
	if pattern == "" || len(pattern) > maxGlobBytes {
		return glob{}, fmt.Errorf("path pattern %q must be 1 to %d bytes", pattern, maxGlobBytes)
	}
	if strings.ContainsFunc(pattern, unicode.IsControl) || strings.Contains(pattern, `\`) {
		return glob{}, fmt.Errorf("path pattern %q must not hold a backslash or control character", pattern)
	}
	var segs []string
	for _, seg := range strings.Split(pattern, "/") {
		switch {
		case seg == "" || seg == "." || seg == "..":
			return glob{}, fmt.Errorf("path pattern %q must be relative to the repository root, with no empty, \".\" or \"..\" segment", pattern)
		case seg == "**":
			if len(segs) > 0 && segs[len(segs)-1] == "**" {
				continue
			}
		case strings.Contains(seg, "**"):
			return glob{}, fmt.Errorf("path pattern %q: \"**\" must be a whole segment", pattern)
		default:
			if _, err := path.Match(seg, ""); errors.Is(err, path.ErrBadPattern) {
				return glob{}, fmt.Errorf("path pattern %q is malformed", pattern)
			}
		}
		segs = append(segs, seg)
	}
	return glob{segs: segs}, nil
}

// match reports whether name, a slash-separated repository path, matches.
func (g glob) match(name string) bool {
	parts := strings.Split(name, "/")
	// seen[i*(len(parts)+1)+j] marks pattern i against parts j as already
	// explored and failed, which keeps several "**" segments linear-ish
	// instead of exponential.
	seen := make([]bool, (len(g.segs)+1)*(len(parts)+1))
	var rec func(i, j int) bool
	rec = func(i, j int) bool {
		if i == len(g.segs) {
			return j == len(parts)
		}
		key := i*(len(parts)+1) + j
		if seen[key] {
			return false
		}
		seen[key] = true
		if g.segs[i] == "**" {
			for k := j; k <= len(parts); k++ {
				if rec(i+1, k) {
					return true
				}
			}
			return false
		}
		if j == len(parts) {
			return false
		}
		ok, _ := path.Match(g.segs[i], parts[j])
		return ok && rec(i+1, j+1)
	}
	return rec(0, 0)
}
