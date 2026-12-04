package proofreq

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Source names where a requirement came from.
type Source string

const (
	// SourceBuiltIn is a requirement from reviewd's own catalog. Built-in
	// requirements leave Requirement.Source empty.
	SourceBuiltIn Source = ""
	// SourceRepository is a rule from the .reviewd.toml on the trusted
	// default-branch base commit.
	SourceRepository Source = "repository"
	// SourceOperator is a rule from a target's proof_rules in the reviewd
	// config file.
	SourceOperator Source = "operator"
)

// Limits on custom rules. They keep proof.md bounded and, together, keep the
// requirement count within what a review can account for.
const (
	// MaxRequirements is the most requirements one review can be held to; the
	// findings validator reads no more proof rows than this.
	MaxRequirements = 32
	// MaxRepositoryRules caps the rules in one .reviewd.toml.
	MaxRepositoryRules = 15
	// MaxOperatorRules caps the proof_rules of one config target.
	MaxOperatorRules = 8
	// MaxPathsPerRule caps the path patterns of one rule.
	MaxPathsPerRule = 32
	// MaxCheckPatternsPerRule caps the check-name patterns of one rule.
	MaxCheckPatternsPerRule = 16
	// MaxWhyRunes caps the length of a rule's why.
	MaxWhyRunes          = 1000
	maxCheckPatternBytes = 64
)

// Rule is a custom proof rule as written in .reviewd.toml or in a target's
// proof_rules. A rule only adds a requirement: it cannot remove, rename, or
// weaken a built-in one.
type Rule struct {
	// ID is the stable name the engine reports back in its proof row.
	ID string `toml:"id"`
	// Tier is a review-method proof tier, or one of its short aliases.
	Tier string `toml:"tier"`
	// Why says what this proof must show.
	Why string `toml:"why"`
	// Paths are repository-root-anchored globs. The rule applies when any
	// changed file matches any of them.
	Paths []string `toml:"paths"`
	// CheckPatterns are substrings a CI check name may carry when it runs
	// this proof. Matching is case-insensitive.
	CheckPatterns []string `toml:"check_patterns"`
	// RequireArtifact names the verification artifacts this proof is expected
	// to leave, from ArtifactKinds.
	RequireArtifact []string `toml:"require_artifact"`
}

// Custom is a validated custom rule, ready to match changed files.
type Custom struct {
	Requirement
	globs []glob
}

// matches reports whether any of files matches any of the rule's globs. It
// gives up with ctx's error once ctx ends: the change's author chooses how
// many files there are and how deep their paths go.
func (c Custom) matches(ctx context.Context, files []string) (bool, error) {
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		for _, g := range c.globs {
			if g.match(f) {
				return true, nil
			}
		}
	}
	return false, nil
}

var ruleID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// tierAliases maps every accepted tier spelling to the review method's tier.
var tierAliases = map[string]string{
	"unit or static": "unit or static", "unit": "unit or static", "static": "unit or static",
	"integration against real dependencies": "integration against real dependencies",
	"integration":                           "integration against real dependencies",
	"contract, golden, snapshot, or replay": "contract, golden, snapshot, or replay",
	"contract":                              "contract, golden, snapshot, or replay",
	"golden":                                "contract, golden, snapshot, or replay",
	"snapshot":                              "contract, golden, snapshot, or replay",
	"replay":                                "contract, golden, snapshot, or replay",
	"scaled or performance":                 "scaled or performance",
	"scaled":                                "scaled or performance",
	"performance":                           "scaled or performance",
	"end-to-end or deployed":                "end-to-end or deployed",
	"end-to-end":                            "end-to-end or deployed",
	"e2e":                                   "end-to-end or deployed",
	"deployed":                              "end-to-end or deployed",
}

// Compile validates rules from source and returns them ready to match. It
// rejects the whole list on the first bad rule: applying only part of a rule
// set would quietly narrow what the author asked for.
func Compile(rules []Rule, source Source) ([]Custom, error) {
	limit := MaxOperatorRules
	if source == SourceRepository {
		limit = MaxRepositoryRules
	}
	if len(rules) > limit {
		return nil, fmt.Errorf("%d proof rules, at most %d allowed", len(rules), limit)
	}
	seen := make(map[string]bool, len(rules))
	out := make([]Custom, 0, len(rules))
	for i, r := range rules {
		c, err := compileRule(r, source)
		if err != nil {
			return nil, fmt.Errorf("proof_rules[%d]: %w", i, err)
		}
		if seen[c.ID] {
			return nil, fmt.Errorf("proof_rules[%d]: duplicate id %q", i, c.ID)
		}
		seen[c.ID] = true
		out = append(out, c)
	}
	return out, nil
}

func compileRule(r Rule, source Source) (Custom, error) {
	if !ruleID.MatchString(r.ID) {
		return Custom{}, fmt.Errorf("id %q must be 1 to 64 of a-z, 0-9, '.', '_' or '-', starting with a letter or digit", r.ID)
	}
	if _, builtIn := byID[r.ID]; builtIn {
		return Custom{}, fmt.Errorf("id %q is a built-in requirement; a custom rule can add proof, never replace built-in proof", r.ID)
	}
	tier, ok := tierAliases[strings.ToLower(strings.TrimSpace(r.Tier))]
	if !ok {
		return Custom{}, fmt.Errorf("id %q: tier %q is not a proof tier (want unit, integration, contract, scaled, or e2e)", r.ID, r.Tier)
	}
	why := strings.Join(strings.Fields(r.Why), " ")
	switch {
	case why == "":
		return Custom{}, fmt.Errorf("id %q: why must not be empty", r.ID)
	case strings.ContainsFunc(why, unprintable):
		return Custom{}, fmt.Errorf("id %q: why must not hold control, format or other unprintable characters", r.ID)
	case utf8.RuneCountInString(why) > MaxWhyRunes:
		return Custom{}, fmt.Errorf("id %q: why is longer than %d characters", r.ID, MaxWhyRunes)
	}
	if len(r.Paths) == 0 || len(r.Paths) > MaxPathsPerRule {
		return Custom{}, fmt.Errorf("id %q: paths must list 1 to %d patterns", r.ID, MaxPathsPerRule)
	}
	globs := make([]glob, 0, len(r.Paths))
	for _, p := range r.Paths {
		g, err := compileGlob(p)
		if err != nil {
			return Custom{}, fmt.Errorf("id %q: %w", r.ID, err)
		}
		globs = append(globs, g)
	}
	patterns, err := checkPatterns(r)
	if err != nil {
		return Custom{}, err
	}
	artifacts, err := requiredArtifacts(r)
	if err != nil {
		return Custom{}, err
	}
	return Custom{
		Requirement: Requirement{ID: r.ID, Tier: tier, Why: why, CheckPatterns: patterns, Artifacts: artifacts, Source: source},
		globs:       globs,
	}, nil
}

func checkPatterns(r Rule) ([]string, error) {
	if len(r.CheckPatterns) > MaxCheckPatternsPerRule {
		return nil, fmt.Errorf("id %q: at most %d check_patterns", r.ID, MaxCheckPatternsPerRule)
	}
	var out []string
	for _, p := range r.CheckPatterns {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" || len(p) > maxCheckPatternBytes || strings.ContainsFunc(p, unprintable) {
			return nil, fmt.Errorf("id %q: check pattern %q must be 1 to %d bytes with no control, format or other unprintable characters", r.ID, p, maxCheckPatternBytes)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// unprintable reports whether r has no visible form of its own: a control or
// format character (such as a bidirectional override), a line separator, or an
// unusual space. Rule text is shown to the reviewer and in the posted review,
// where such a character could hide or reorder what is read.
func unprintable(r rune) bool { return !unicode.IsPrint(r) }

func requiredArtifacts(r Rule) ([]string, error) {
	var out []string
	for _, a := range r.RequireArtifact {
		if _, ok := artifactKinds[a]; !ok {
			return nil, fmt.Errorf("id %q: require_artifact %q is not one of %s", r.ID, a, strings.Join(ArtifactKinds(), ", "))
		}
		if slices.Contains(out, a) {
			return nil, fmt.Errorf("id %q: require_artifact lists %q twice", r.ID, a)
		}
		out = append(out, a)
	}
	return out, nil
}

// Merge combines repository and operator rules. An operator rule replaces a
// repository rule with the same id, because the operator's config is the
// more trusted of the two; replaced lists those ids. Repository rules keep
// their order and operator rules follow.
func Merge(repo, operator []Custom) (merged []Custom, replaced []string) {
	ops := make(map[string]bool, len(operator))
	for _, c := range operator {
		ops[c.ID] = true
	}
	for _, c := range repo {
		if ops[c.ID] {
			replaced = append(replaced, c.ID)
			continue
		}
		merged = append(merged, c)
	}
	return append(merged, operator...), replaced
}

// ForFilesWith returns the built-in requirements for files, followed by each
// custom rule that a changed file matches, in rule order. Custom rules only
// add: every built-in requirement ForFiles returns is still returned. If ctx
// ends while rules are being matched it returns no requirements and an error
// wrapping ctx's, never a partial list.
func ForFilesWith(ctx context.Context, files []string, custom []Custom) ([]Requirement, error) {
	out := ForFiles(files)
	for _, c := range custom {
		matched, err := c.matches(ctx, files)
		if err != nil {
			return nil, fmt.Errorf("matching proof rule %q: %w", c.ID, err)
		}
		if matched {
			out = append(out, c.Requirement)
		}
	}
	return out, nil
}
