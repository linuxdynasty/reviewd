package proofreq

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// maxRules compiles the most rules a review can hold, each with the most
// paths, every one made by format from the rule and path numbers.
func maxRules(t *testing.T, format string) []Custom {
	t.Helper()
	var out []Custom
	for src, n := range map[Source]int{SourceRepository: MaxRepositoryRules, SourceOperator: MaxOperatorRules} {
		rules := make([]Rule, n)
		for i := range rules {
			paths := make([]string, MaxPathsPerRule)
			for j := range paths {
				paths[j] = fmt.Sprintf(format, i, j)
			}
			rules[i] = Rule{ID: fmt.Sprintf("%s-%d", src, i), Tier: "unit", Why: "x", Paths: paths}
		}
		c, err := Compile(rules, src)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, c...)
	}
	return out
}

// One large shape must stay clear of the bound: 3000 files, GitHub's most, all
// renamed, 16 segments deep, under the most rules with two short pattern
// shapes. Deeper paths or other patterns can reach the bound; this says nothing
// about them. Work is proportional to the files, so a hundredth is measured.
func TestTheLargestOrdinaryChangeStaysInsideTheBudget(t *testing.T) {
	dir := "services/payments-gateway/modules/settlement/src/main/java/com/example/platform/payments/reconciliation/internal/adapters/persistence/"
	var head, previous []string
	for i := range 30 {
		head = append(head, fmt.Sprintf("%sFile%d.go", dir, i))
		previous = append(previous, fmt.Sprintf("%sOld%d.go", dir, i))
	}
	// A directory pattern, and the extension pattern that reads every segment.
	for _, format := range []string{"**/zz%d-%d/*.go", "**/*.zz%d-%d"} {
		got, err := ForChange(context.Background(), head, previous, maxRules(t, format))
		if err != nil {
			t.Fatal(err)
		}
		if full := got.Work * 100; full > maxMatchWork*3/4 {
			t.Errorf("%s: 3000 renamed files would spend %d of %d, want at most three quarters", format, full, maxMatchWork)
		}
	}
}

// A path is split once for each rule, however many patterns the rule has, and
// each pattern is then charged the steps it takes and the segments it reads.
func TestWorkChargesThePathOncePerRule(t *testing.T) {
	r := uiRule()
	r.Paths = []string{"a/x", "b/x", "c/x"}
	custom, err := Compile([]Rule{r}, SourceRepository)
	if err != nil {
		t.Fatal(err)
	}
	name := "docs/" + strings.Repeat("n", 100) + ".md"
	got, err := ForChange(context.Background(), []string{name}, nil, custom)
	if err != nil {
		t.Fatal(err)
	}
	// One step per pattern: its first segment does not match "docs".
	if want := len(name) + 3*(1+len("docs")); got.Work != want {
		t.Errorf("work = %d, want %d", got.Work, want)
	}
}

// A walk that fails before any "**" must not allocate the memo, whose size is
// pattern segments times path segments and is not covered by its few steps.
func TestAWalkWithoutADoubleStarAllocatesNoMemo(t *testing.T) {
	g, err := compileGlob(strings.Repeat("a/", 100) + "**")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(strings.Repeat("d/", 10000)+"x", "/")
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	matched, steps, _ := g.walkParts(parts)
	runtime.ReadMemStats(&after)
	if n := after.TotalAlloc - before.TotalAlloc; matched || steps != 1 || n > 64<<10 {
		t.Errorf("matched %v in %d steps allocating %d bytes, want no match, 1 step, under 64 KiB", matched, steps, n)
	}
}
