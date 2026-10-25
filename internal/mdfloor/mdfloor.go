// Package mdfloor guards a body of Markdown instructions against being quietly
// weakened. A test that greps for a phrase passes when a section's body is
// deleted but its heading, or the same word elsewhere, remains. The floor records,
// for every section, the fewest words it may shrink to; a test fails when a
// section is deleted, gutted, or added without being recorded. Shrinking a
// section on purpose is a visible diff to the floor file.
package mdfloor

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
)

// Update, set by `-update-method-floor`, makes tests rewrite their floor file
// instead of checking it.
var Update = flag.Bool("update-method-floor", false, "rewrite the method floor files from the current text")

// keepPercent is how much of a section's current size is required. A small
// edit is free; removing a fifth of a section is not.
const keepPercent = 85

// Section is one heading's body size.
type Section struct {
	Key   string
	Words int
}

// Sections splits md on its headings and counts the words in each body, code
// fences included. module names the file and prefixes each key.
func Sections(module, md string) []Section {
	var out []Section
	seen := map[string]int{}
	key := module + "#(preamble)"
	words := 0
	flush := func() {
		if words > 0 || !strings.HasSuffix(key, "#(preamble)") {
			out = append(out, Section{Key: key, Words: words})
		}
	}
	for _, line := range strings.Split(md, "\n") {
		if title, ok := heading(line); ok {
			flush()
			k := module + "#" + title
			seen[k]++
			if seen[k] > 1 {
				k = fmt.Sprintf("%s (%d)", k, seen[k])
			}
			key, words = k, 0
			continue
		}
		words += len(strings.Fields(line))
	}
	flush()
	return out
}

func heading(line string) (string, bool) {
	t := strings.TrimLeft(line, " ")
	n := 0
	for n < len(t) && t[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || n >= len(t) || t[n] != ' ' {
		return "", false
	}
	return strings.TrimSpace(t[n:]), true
}

// Write records a floor for secs in path.
func Write(path string, secs []Section) error {
	floor := map[string]int{}
	for _, s := range secs {
		floor[s.Key] = s.Words * keepPercent / 100
	}
	keys := make([]string, 0, len(floor))
	for k := range floor {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("{\n")
	for i, k := range keys {
		kj, _ := json.Marshal(k)
		sep := ","
		if i == len(keys)-1 {
			sep = ""
		}
		fmt.Fprintf(&b, "  %s: %d%s\n", kj, floor[k], sep)
	}
	b.WriteString("}\n")
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// Verify compares secs with the floor in path and returns what is wrong.
func Verify(path string, secs []Section) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return []string{fmt.Sprintf("no floor file at %s: create it with `go test -update-method-floor`", path)}
	}
	floor := map[string]int{}
	if err := json.Unmarshal(raw, &floor); err != nil {
		return []string{fmt.Sprintf("floor file %s is not valid: %v", path, err)}
	}
	var problems []string
	have := map[string]int{}
	for _, s := range secs {
		have[s.Key] = s.Words
		min, ok := floor[s.Key]
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("section %q is not in the floor file; record it with `go test -update-method-floor`", s.Key))
		case s.Words < min:
			problems = append(problems, fmt.Sprintf("section %q shrank to %d words, below its floor of %d: was it gutted?", s.Key, s.Words, min))
		}
	}
	for k := range floor {
		if _, ok := have[k]; !ok {
			problems = append(problems, fmt.Sprintf("section %q is gone: a rule was deleted", k))
		}
	}
	sort.Strings(problems)
	return problems
}

// Normalize lowercases s, drops Markdown emphasis and code ticks, and collapses
// whitespace, so a pinned sentence matches however the prose is wrapped or
// formatted.
func Normalize(s string) string {
	s = strings.NewReplacer("*", "", "`", "").Replace(strings.ToLower(s))
	return strings.Join(strings.Fields(s), " ")
}

// CheckPins reports each sentence in pins that is missing from the module it is
// pinned to. read returns a module's text. A pin protects a rule whose meaning
// an edit could invert without changing the word count.
func CheckPins(read func(module string) (string, error), pins map[string][]string) []string {
	var problems []string
	modules := make([]string, 0, len(pins))
	for m := range pins {
		modules = append(modules, m)
	}
	sort.Strings(modules)
	for _, m := range modules {
		text, err := read(m)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: cannot read: %v", m, err))
			continue
		}
		norm := Normalize(text)
		for _, p := range pins[m] {
			if !strings.Contains(norm, Normalize(p)) {
				problems = append(problems, fmt.Sprintf("%s: the rule %q is missing or was reworded", m, p))
			}
		}
	}
	return problems
}

// ruleTokens are the words that carry a rule's strength or a finding's grade.
// Changing the severity of a finding or softening "must" does not change a
// section's length, so the floor alone cannot see it.
var ruleTokens = []string{"p0", "p1", "p2", "p3", "p2-blocking", "never", "must", "blocks", "blocked", "ready"}

// TokenCounts counts each rule token in md, keyed "module|token".
func TokenCounts(module, md string) map[string]int {
	counts := map[string]int{}
	want := map[string]bool{}
	for _, t := range ruleTokens {
		want[t] = true
	}
	for _, w := range strings.FieldsFunc(strings.ToLower(md), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-')
	}) {
		if want[w] {
			counts[module+"|"+w]++
		}
	}
	return counts
}

// WriteTokens records exact rule-token counts in path.
func WriteTokens(path string, counts map[string]int) error {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("{\n")
	for i, k := range keys {
		kj, _ := json.Marshal(k)
		sep := ","
		if i == len(keys)-1 {
			sep = ""
		}
		fmt.Fprintf(&b, "  %s: %d%s\n", kj, counts[k], sep)
	}
	b.WriteString("}\n")
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// VerifyTokens requires the counts to equal the recorded ones. Any change is a
// reviewable edit to the recorded file, made on purpose with the update flag.
func VerifyTokens(path string, counts map[string]int) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return []string{fmt.Sprintf("no token file at %s: create it with `go test -update-method-floor`", path)}
	}
	rec := map[string]int{}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return []string{fmt.Sprintf("token file %s is not valid: %v", path, err)}
	}
	seen := map[string]bool{}
	var problems []string
	for k, n := range counts {
		seen[k] = true
		if rec[k] != n {
			problems = append(problems, fmt.Sprintf("%s: %d, recorded %d: a severity, \"must\", \"never\" or \"blocks\" changed; if it was meant, update the recorded counts", k, n, rec[k]))
		}
	}
	for k, n := range rec {
		if !seen[k] {
			problems = append(problems, fmt.Sprintf("%s: now 0, recorded %d: a rule word is gone", k, n))
		}
	}
	sort.Strings(problems)
	return problems
}
