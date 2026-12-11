package proofreq

import (
	"slices"
	"strings"
	"unicode"
)

// Check is one CI check run on the reviewed commit.
type Check struct {
	Name       string
	Status     string
	Conclusion string
}

// CIVerified returns, by requirement id, the passing checks that prove each
// requirement CI has already settled: at least one check naming one of its
// CheckPatterns as whole words succeeded, and every check matching them at
// all succeeded, was skipped, or was neutral. A matching check that is
// unfinished, failed, or cancelled leaves the requirement for the reviewer to
// judge, as does a requirement with no such check or no CheckPatterns.
//
// The evidence is the check's name and result, not its test output, so a
// green job whose own tests skipped still counts.
func CIVerified(reqs []Requirement, checks []Check) map[string][]string {
	out := map[string][]string{}
	for _, r := range reqs {
		if names := passing(r.CheckPatterns, checks); len(names) > 0 {
			out[r.ID] = names
		}
	}
	return out
}

// passing returns the successful checks naming a pattern, or nil if any
// loosely matching check is unfinished or did not pass. The veto is loose and
// the credit strict, so a doubtful name never settles proof.
func passing(patterns []string, checks []Check) []string {
	var names []string
	for _, c := range checks {
		if !MatchesPattern(c.Name, patterns) {
			continue
		}
		if c.Status != "completed" {
			return nil
		}
		switch c.Conclusion {
		case "success":
			if namesPattern(c.Name, patterns) {
				names = append(names, c.Name)
			}
		case "skipped", "neutral":
		default:
			return nil
		}
	}
	return names
}

// namesPattern reports whether checkName holds the words of one of patterns in
// order and adjacent, the last of them possibly plural. A substring such as
// "core" in "Scorecard" is not a match.
func namesPattern(checkName string, patterns []string) bool {
	name := words(checkName)
	for _, p := range patterns {
		want := words(p)
		if len(want) == 0 {
			continue
		}
		last := len(want) - 1
		for i := 0; i+last < len(name); i++ {
			tail := name[i+last]
			if slices.Equal(name[i:i+last], want[:last]) && (tail == want[last] || tail == want[last]+"s") {
				return true
			}
		}
	}
	return false
}

// words splits s into its lowercase runs of letters and digits.
func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}
