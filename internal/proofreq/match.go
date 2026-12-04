package proofreq

import (
	"context"
	"fmt"
	"strings"
)

// maxMatchWork bounds the glob matching of one review, over every rule, path
// and previous path together, in units of one matching step, one path byte
// split, or one segment byte handed to a pattern (more for a long pattern
// segment). The change's author chooses
// how many paths there are, how deep they go and how long their segments are,
// so a bound on any one of them would not bound the review. Cost grows
// mostly with path depth and with how many segments a wildcard pattern gets
// through, so no file count or path length is safe in general: a large change
// with deep paths under many rules can run out, and the unsettled rules are
// then required. TestTheLargestOrdinaryChangeStaysInsideTheBudget holds one
// measured shape under three quarters of it.
// Spending all of it can take minutes on a loaded host, longest for patterns
// with character classes, which cost more than the units charged for them.
// Patterns come from the base branch or the operator, and matching still stops
// when the review is cancelled between paths.
const maxMatchWork = 1 << 30

// budget is the matching work one review has left.
type budget struct {
	limit, left int
}

// match reports whether parts, a path of size bytes split into segments,
// matches g. ok is false, and nothing is walked, when the worst case of walking
// it does not fit in what is left.
func (b *budget) match(g glob, parts []string, size int) (matched, ok bool) {
	// Each (pattern segment, path segment) pair is entered at most twice, and
	// each pattern segment reads each path segment at most once.
	worst := 2*(len(g.segs)+1)*(len(parts)+1) + 1 + g.weight*size + g.fixedSum*len(parts)
	if worst > b.left {
		return false, false
	}
	matched, steps, read := g.walkParts(parts)
	b.left -= steps + read
	return matched, true
}

// matchesPath reports whether name matches any of the rule's globs. settled is
// false when the budget ran out before that was known.
func (c Custom) matchesPath(name string, b *budget) (matched, settled bool) {
	if len(name) > b.left {
		return false, false
	}
	b.left -= len(name)
	parts := strings.Split(name, "/")
	for _, g := range c.globs {
		matched, ok := b.match(g, parts, len(name))
		if !ok {
			return false, false
		}
		if matched {
			return true, true
		}
	}
	return false, true
}

// ruleMatch is what matching one rule against a change established.
type ruleMatch struct {
	head bool
	// previous holds the indices of the previous paths that matched, when no
	// head path did.
	previous []int
	// assumed is set when the budget ran out before any path matched.
	assumed bool
}

func (m ruleMatch) applies() bool { return m.head || m.assumed || len(m.previous) > 0 }

// match matches the rule against the head paths and, only if none of them
// matches, against every previous path. It gives up with ctx's error once ctx
// ends.
func (c Custom) match(ctx context.Context, head, previous []string, b *budget) (ruleMatch, error) {
	for _, f := range head {
		if err := ctx.Err(); err != nil {
			return ruleMatch{}, err
		}
		matched, settled := c.matchesPath(f, b)
		if !settled {
			return ruleMatch{assumed: true}, nil
		}
		if matched {
			return ruleMatch{head: true}, nil
		}
	}
	var m ruleMatch
	for i, f := range previous {
		if err := ctx.Err(); err != nil {
			return ruleMatch{}, err
		}
		matched, settled := c.matchesPath(f, b)
		if !settled {
			m.assumed = len(m.previous) == 0
			break
		}
		if matched {
			m.previous = append(m.previous, i)
		}
	}
	return m, nil
}

// Change is the proof one change owes.
type Change struct {
	// Requirements are the built-in ones in catalog order, then each custom
	// rule that applies, in rule order.
	Requirements []Requirement
	// PreviousOnly holds, by requirement id, the indices of the previous paths
	// that matched a requirement no head path matched.
	PreviousOnly map[string][]int
	// Work is the glob matching spent, out of the review's budget.
	Work int
}

// ForChange returns the proof a change owes. head are the changed paths as
// named at the head and previous are the paths its renames left: a rename owes
// proof under both names. Custom rules only add. Matching is bounded for the
// whole change; a rule the bound leaves unsettled applies, with Assumed set,
// so no path can escape a rule by being expensive to match. If ctx ends while
// rules are being matched it returns nothing and an error wrapping ctx's,
// never a partial list.
func ForChange(ctx context.Context, head, previous []string, custom []Custom) (Change, error) {
	return forChange(ctx, head, previous, custom, maxMatchWork)
}

func forChange(ctx context.Context, head, previous []string, custom []Custom, limit int) (Change, error) {
	out := Change{PreviousOnly: map[string][]int{}}
	need := map[string]bool{}
	for _, r := range ForFiles(head) {
		need[r.ID] = true
	}
	atHead := make(map[string]bool, len(need))
	for id := range need {
		atHead[id] = true
	}
	for i, f := range previous {
		for _, r := range ForFiles([]string{f}) {
			need[r.ID] = true
			if !atHead[r.ID] {
				out.PreviousOnly[r.ID] = append(out.PreviousOnly[r.ID], i)
			}
		}
	}
	for _, r := range catalog {
		if need[r.ID] {
			out.Requirements = append(out.Requirements, r)
		}
	}
	b := &budget{limit: limit, left: limit}
	for _, c := range custom {
		m, err := c.match(ctx, head, previous, b)
		if err != nil {
			return Change{}, fmt.Errorf("matching proof rule %q: %w", c.ID, err)
		}
		if !m.applies() {
			continue
		}
		req := c.Requirement
		req.Assumed = m.assumed
		out.Requirements = append(out.Requirements, req)
		if len(m.previous) > 0 {
			out.PreviousOnly[c.ID] = m.previous
		}
	}
	out.Work = b.limit - b.left
	return out, nil
}

// ForFilesWith is ForChange for a change with no renames: the built-in
// requirements for files, followed by each custom rule that applies.
func ForFilesWith(ctx context.Context, files []string, custom []Custom) ([]Requirement, error) {
	out, err := ForChange(ctx, files, nil, custom)
	return out.Requirements, err
}
