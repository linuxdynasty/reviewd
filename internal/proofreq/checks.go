package proofreq

import "strings"

// MatchesPattern reports whether checkName contains any non-empty pattern from
// patterns, compared case-insensitively.
func MatchesPattern(checkName string, patterns []string) bool {
	lower := strings.ToLower(checkName)
	for _, p := range patterns {
		if p == "" {
			continue
		}
		if strings.Contains(lower, strings.ToLower(p)) {
			return true
		}
	}
	return false
}

// MatchesCheck reports whether checkName could evidence r, matching either
// r.CheckPatterns or the keywords of any verification artifact r expects.
func MatchesCheck(r Requirement, checkName string) bool {
	if MatchesPattern(checkName, r.CheckPatterns) {
		return true
	}
	for _, kind := range r.Artifacts {
		if MatchesPattern(checkName, ArtifactKeywords(kind)) {
			return true
		}
	}
	return false
}

// MatchesAnyCheck reports whether checkName matches any requirement in reqs.
func MatchesAnyCheck(reqs []Requirement, checkName string) bool {
	for _, r := range reqs {
		if MatchesCheck(r, checkName) {
			return true
		}
	}
	return false
}

// MatchesAnyCheckWord reports whether checkName names any requirement's
// CheckPatterns as whole words (as in CIVerified), avoiding false positives
// from unrelated substrings such as "test" inside "deploy-latest".
func MatchesAnyCheckWord(reqs []Requirement, checkName string) bool {
	for _, r := range reqs {
		if namesPattern(checkName, r.CheckPatterns) {
			return true
		}
	}
	return false
}
