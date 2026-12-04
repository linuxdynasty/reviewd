package proofreq

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func deepRules(t *testing.T) []Custom {
	t.Helper()
	other := uiRule()
	other.ID, other.Paths = "other-proof", []string{"lib/**"}
	custom, err := Compile([]Rule{uiRule(), other}, SourceRepository)
	if err != nil {
		t.Fatal(err)
	}
	return custom
}

// assumed returns the ids of the requirements applied without a match.
func assumed(reqs []Requirement) []string {
	var out []string
	for _, r := range reqs {
		if r.Assumed {
			out = append(out, r.ID)
		}
	}
	return out
}

// longRules are deepRules with a 128-segment pattern each, so that a path of
// four million segments cannot be matched within the budget.
func longRules(t *testing.T) []Custom {
	t.Helper()
	a, b := uiRule(), uiRule()
	a.Paths = []string{"apps/console/**", strings.Repeat("a/", 127) + "b"}
	b.ID, b.Paths = "other-proof", []string{strings.Repeat("l/", 127) + "b"}
	custom, err := Compile([]Rule{a, b}, SourceRepository)
	if err != nil {
		t.Fatal(err)
	}
	return custom
}

var hugePath = strings.Repeat("d/", 1<<22) + "x.bin"

// Depth alone is no reason to apply or skip a rule: a deep path the budget
// covers is matched exactly.
func TestADeepPathWithinTheBudgetIsMatchedExactly(t *testing.T) {
	deep := strings.Repeat("d/", 5000) + "x.bin"
	got, err := ForChange(context.Background(), []string{"apps/console/" + deep}, nil, deepRules(t))
	if err != nil {
		t.Fatal(err)
	}
	if ids := IDs(got.Requirements); !slices.Equal(ids, []string{"console-e2e"}) || assumed(got.Requirements) != nil {
		t.Errorf("requirements = %v, assumed %v, want only console-e2e, matched", ids, assumed(got.Requirements))
	}
}

// A path too deep to match within the budget must not escape a rule: every
// rule not settled applies, and says it was not matched.
func TestAPathOverTheBudgetAppliesEveryRule(t *testing.T) {
	got, err := ForChange(context.Background(), []string{hugePath}, nil, longRules(t))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"console-e2e", "other-proof"}
	if ids := IDs(got.Requirements); !slices.Equal(ids, want) || !slices.Equal(assumed(got.Requirements), want) {
		t.Errorf("requirements = %v, assumed %v, want %v, both assumed", ids, assumed(got.Requirements), want)
	}
	if got.Work > maxMatchWork {
		t.Errorf("work = %d, over the budget %d", got.Work, maxMatchWork)
	}
}

// The budget is one per review, spent by every file, rule and previous path,
// and a rule settled before it ran out keeps its real answer.
func TestTheMatchBudgetIsSharedAcrossTheWholeChange(t *testing.T) {
	custom := deepRules(t)
	files := slices.Repeat([]string{"apps/other/x.bin"}, 100)

	full, err := forChange(context.Background(), files, files, custom, maxMatchWork)
	if err != nil || len(full.Requirements) != 0 {
		t.Fatalf("forChange() = %v, %v, want nothing matched", IDs(full.Requirements), err)
	}
	if full.Work == 0 {
		t.Fatal("matching charged no work")
	}
	exact, err := forChange(context.Background(), files, files, custom, full.Work+1000)
	if err != nil || len(exact.Requirements) != 0 {
		t.Errorf("forChange(budget with slack) = %v, %v, want nothing", IDs(exact.Requirements), err)
	}

	// Half the total covers the first rule's head and previous paths only
	// when the two rules cost the same, so give a little more than half.
	half, err := forChange(context.Background(), files, files, custom, full.Work*6/10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := IDs(half.Requirements); !slices.Equal(ids, []string{"other-proof"}) || !slices.Equal(assumed(half.Requirements), []string{"other-proof"}) {
		t.Errorf("requirements = %v, assumed %v, want only the unsettled rule", ids, assumed(half.Requirements))
	}
	if half.Work > full.Work*6/10 {
		t.Errorf("work = %d, over its budget %d", half.Work, full.Work*6/10)
	}

	// Enough for every head path but not the previous ones: still assumed,
	// and with nothing claimed about a previous path.
	headOnly, err := forChange(context.Background(), files, nil, custom[:1], maxMatchWork)
	if err != nil {
		t.Fatal(err)
	}
	short, err := forChange(context.Background(), files, files, custom[:1], headOnly.Work+200)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(assumed(short.Requirements), []string{"console-e2e"}) || len(short.PreviousOnly) != 0 {
		t.Errorf("assumed = %v, previous only = %v, want console-e2e assumed and no previous claim", assumed(short.Requirements), short.PreviousOnly)
	}
}

// A rule a path really matched applies normally, even if the budget then runs
// out before its other previous paths are read.
func TestARealMatchIsNotReportedAsAssumed(t *testing.T) {
	previous := []string{"apps/console/y.bin", hugePath}
	got, err := ForChange(context.Background(), []string{"docs/a.md"}, previous, longRules(t)[:1])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(IDs(got.Requirements), []string{"console-e2e"}) || assumed(got.Requirements) != nil {
		t.Errorf("requirements = %v, assumed %v", IDs(got.Requirements), assumed(got.Requirements))
	}
	if !slices.Equal(got.PreviousOnly["console-e2e"], []int{0}) {
		t.Errorf("previous only = %v, want the path that matched", got.PreviousOnly)
	}
}

func TestPreviousPathsOweProofAndAreNamedByIndex(t *testing.T) {
	head := []string{"docs/a.md", "lib/x.bin"}
	previous := []string{"docs/b.md", "apps/console/y.bin", "go/internal/queue/claim.go", "lib/z.bin"}
	custom := deepRules(t)
	got, err := ForChange(context.Background(), head, previous, custom)
	if err != nil {
		t.Fatal(err)
	}
	want, err := ForFilesWith(context.Background(), append(slices.Clone(head), previous...), custom)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(IDs(got.Requirements), IDs(want)) {
		t.Errorf("requirements = %v, want %v as for all paths together", IDs(got.Requirements), IDs(want))
	}
	if !slices.Equal(got.PreviousOnly["console-e2e"], []int{1}) || !slices.Equal(got.PreviousOnly["contention"], []int{2}) {
		t.Errorf("previous only = %v", got.PreviousOnly)
	}
	if got.PreviousOnly["other-proof"] != nil {
		t.Errorf("other-proof matches a head path but is listed as previous only: %v", got.PreviousOnly)
	}
}

// pollCounter counts how often matching asks whether it was cancelled, which
// is once per path matched against a rule.
type pollCounter struct {
	context.Context
	polls int
}

func (c *pollCounter) Err() error {
	c.polls++
	return nil
}

func TestEachPathIsMatchedAgainstARuleOnce(t *testing.T) {
	ctx := &pollCounter{Context: context.Background()}
	head := slices.Repeat([]string{"x.bin"}, 7)
	previous := slices.Repeat([]string{"y.bin"}, 5)
	if _, err := ForChange(ctx, head, previous, deepRules(t)[:1]); err != nil {
		t.Fatal(err)
	}
	if ctx.polls != 12 {
		t.Errorf("polls = %d, want 12: 7 head and 5 previous paths, each once", ctx.polls)
	}
}
