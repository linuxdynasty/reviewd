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
	// weights holds, by segment, the work charged for each path byte it reads,
	// and weight their sum.
	weights []int
	weight  int
	// fixed holds, by segment, the work charged for each comparison whatever
	// the path segment, and fixedSum their sum.
	fixed    []int
	fixedSum int
}

// wildcardRun is the pattern length that adds one unit to the cost of a byte
// read, and chunkRun the length that adds one to the cost of a comparison.
const (
	wildcardRun = 8
	chunkRun    = 16
)

// newGlob returns the glob of segs. A run after a "*" is compared again at
// each position of a path segment, so a long segment holding one costs more
// for every byte read; any other segment is compared once. path.Match also walks a
// pattern segment to its end after it has failed, however short the name.
func newGlob(segs []string) glob {
	g := glob{segs: segs, weights: make([]int, len(segs)), fixed: make([]int, len(segs))}
	for i, seg := range segs {
		if seg == "**" {
			continue
		}
		g.weights[i] = 1
		if strings.Contains(seg, "*") {
			g.weights[i] = max(1, len(seg)/wildcardRun)
		}
		g.weight += g.weights[i]
		g.fixed[i] = len(seg) / chunkRun
		g.fixedSum += g.fixed[i]
	}
	return g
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
			if reversedRange(seg) {
				return glob{}, fmt.Errorf("path pattern %q holds a character range that runs backwards, which matches nothing by itself", pattern)
			}
		}
		segs = append(segs, seg)
	}
	return newGlob(segs), nil
}

// reversedRange reports whether a character class in seg, a segment
// path.Match accepts, holds a range whose first character is after its last.
// path.Match takes such a range and never matches it. In an accepted segment a
// "-" inside a class is always a range, with its two ends on either side.
func reversedRange(seg string) bool {
	rs := []rune(seg)
	inClass := false
	for i, r := range rs {
		switch {
		case r == '[':
			inClass = true
		case r == ']':
			inClass = false
		case r == '-' && inClass && rs[i-1] > rs[i+1]:
			return true
		}
	}
	return false
}

// match reports whether name, a slash-separated repository path, matches.
func (g glob) match(name string) bool {
	matched, _ := g.walk(name)
	return matched
}

// walk is match that also reports how many matching steps it took, so a test
// can bound the work without timing it.
func (g glob) walk(name string) (matched bool, steps int) {
	matched, steps, _ = g.walkParts(strings.Split(name, "/"))
	return matched, steps
}

// walkParts is walk over a path already split into its segments. read is the
// weighted bytes of the segments handed to path.Match, which may scan all of
// each.
func (g glob) walkParts(parts []string) (matched bool, steps, read int) {
	// seen[i*(len(parts)+1)+j] marks pattern segment i against path segment j
	// as already explored and failed. Each pair is explored once and does
	// constant work apart from one path.Match, so the cost is proportional to
	// pattern segments times path segments however many "**" there are. Pairs
	// reached before the first "**" cannot be reached again, so seen is made
	// only there and a walk that fails earlier allocates nothing for it.
	var seen []bool
	var rec func(i, j int) bool
	rec = func(i, j int) bool {
		steps++
		if i == len(g.segs) {
			return j == len(parts)
		}
		if seen == nil && g.segs[i] == "**" {
			seen = make([]bool, (len(g.segs)+1)*(len(parts)+1))
		}
		if seen != nil {
			key := i*(len(parts)+1) + j
			if seen[key] {
				return false
			}
			seen[key] = true
		}
		if g.segs[i] == "**" {
			// "**" matches nothing here, or takes one path segment and stays.
			// Trying every suffix in a loop would be quadratic in path depth.
			return rec(i+1, j) || (j < len(parts) && rec(i, j+1))
		}
		if j == len(parts) {
			return false
		}
		read += g.weights[i]*len(parts[j]) + g.fixed[i]
		ok, _ := path.Match(g.segs[i], parts[j])
		return ok && rec(i+1, j+1)
	}
	matched = rec(0, 0)
	return matched, steps, read
}
