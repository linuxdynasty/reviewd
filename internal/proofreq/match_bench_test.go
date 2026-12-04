package proofreq

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// benchRules compiles the most rules a review can hold, each with the most
// paths, every one made by pattern.
func benchRules(b *testing.B, pattern func(rule, path int) string) []Custom {
	b.Helper()
	var out []Custom
	for src, n := range map[Source]int{SourceRepository: MaxRepositoryRules, SourceOperator: MaxOperatorRules} {
		rules := make([]Rule, n)
		for i := range rules {
			paths := make([]string, MaxPathsPerRule)
			for j := range paths {
				paths[j] = pattern(i, j)
			}
			rules[i] = Rule{ID: fmt.Sprintf("%s-%d", src, i), Tier: "unit", Why: "x", Paths: paths}
		}
		c, err := Compile(rules, src)
		if err != nil {
			b.Fatal(err)
		}
		out = append(out, c...)
	}
	return out
}

func benchFiles(n int, name string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d.go", name, i)
	}
	return out
}

func benchMatch(b *testing.B, files []string, custom []Custom) {
	b.Helper()
	b.ReportAllocs()
	var applied int
	for b.Loop() {
		reqs, err := ForFilesWith(context.Background(), files, custom)
		if err != nil {
			b.Fatal(err)
		}
		applied = len(reqs)
	}
	b.ReportMetric(float64(applied), "requirements")
}

// One 31-segment pattern against one 1000-segment path.
func BenchmarkDeepPathMatch(b *testing.B) {
	g, err := compileGlob(strings.Repeat("**/a/", 15) + "zz")
	if err != nil {
		b.Fatal(err)
	}
	name := strings.Repeat("a/", 999) + "b"
	b.ReportAllocs()
	var steps int
	for b.Loop() {
		_, steps = g.walk(name)
	}
	b.ReportMetric(float64(steps), "steps")
}

// The most files GitHub lists, all deep, under the most rules, none matching.
// At the unbounded commit this takes minutes: run it with -benchtime 1x.
func BenchmarkHostileReview(b *testing.B) {
	custom := benchRules(b, func(i, j int) string { return fmt.Sprintf("%szz%d-%d", strings.Repeat("**/a/", 15), i, j) })
	benchMatch(b, benchFiles(3000, strings.Repeat("a/", 999)), custom)
}

// A slice of the hostile review small enough to time before and after.
func BenchmarkHostileSlice(b *testing.B) {
	custom := benchRules(b, func(i, j int) string { return fmt.Sprintf("%szz%d-%d", strings.Repeat("**/a/", 15), i, j) })
	benchMatch(b, benchFiles(4, strings.Repeat("a/", 999)), custom)
}

// The most files and rules at ordinary depth: no bound may be reached here.
func BenchmarkLargeOrdinaryReview(b *testing.B) {
	custom := benchRules(b, func(i, j int) string { return fmt.Sprintf("**/zz%d-%d/*.go", i, j) })
	benchMatch(b, benchFiles(3000, "services/api/internal/store/query/file"), custom)
}

// Many globs that each read long segments: the bytes, not the steps, are what
// the budget has to count here.
func BenchmarkLongSegmentReview(b *testing.B) {
	custom := benchRules(b, func(i, j int) string { return fmt.Sprintf("**/*zz%d-%d", i, j) })
	benchMatch(b, benchFiles(3000, strings.Repeat(strings.Repeat("n", 250)+"/", 15)), custom)
}
