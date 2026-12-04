package packet

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// pollCounter counts how often rule matching asks whether it was cancelled,
// which is once per path matched against a rule.
type pollCounter struct {
	context.Context
	polls int
}

func (c *pollCounter) Err() error {
	c.polls++
	return nil
}

func TestApplyProofMatchesTheHeadListOnce(t *testing.T) {
	src := baseSource()
	src.files = renamesOutOfCore(50)
	p, _ := build(t, src)
	ctx := &pollCounter{Context: context.Background()}
	// core-proof matches no head path, so every head and previous path is read.
	if err := p.ApplyProof(ctx, coreRules(t)[:1], nil); err != nil {
		t.Fatal(err)
	}
	if ctx.polls != 100 {
		t.Errorf("polls = %d, want 100: 50 head and 50 previous paths, each once", ctx.polls)
	}
}

// longRules have a 128-segment pattern each, so that a path of four million
// segments cannot be matched within the budget.
func longRules(t *testing.T) []proofreq.Custom {
	t.Helper()
	long := []string{strings.Repeat("a/", 127) + "b"}
	rules, err := proofreq.Compile([]proofreq.Rule{
		{ID: "core-proof", Tier: "contract", Why: "Core suite ran.", Paths: long},
		{ID: "go-proof", Tier: "unit", Why: "Go suite ran.", Paths: long},
	}, proofreq.SourceRepository)
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

// A path too deep to match must not drop a repository's rule, and proof.md
// must say why a rule nothing visibly matches is required.
func TestAPathOverTheMatchBudgetStillOwesEveryRule(t *testing.T) {
	src := baseSource()
	src.files = []github.File{{Filename: strings.Repeat("d/", 1<<22) + "x.bin", PreviousFilename: "core/y.bin", Status: "renamed"}}
	p, dir := build(t, src)
	if err := p.ApplyProof(context.Background(), longRules(t), nil); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range p.ProofRequirements {
		ids = append(ids, r.ID)
	}
	proof := read(t, dir, "proof.md")
	for _, id := range []string{"core-proof", "go-proof"} {
		if !slices.Contains(ids, id) {
			t.Fatalf("requirements = %v, lost %s", ids, id)
		}
		got := section(t, proof, id)
		if !strings.Contains(got, "reviewd could not match this rule's paths within its work limit") {
			t.Errorf("%s section does not say it was not matched", id)
		}
		if strings.Contains(got, previousNote) {
			t.Errorf("%s section claims a previous-path match it did not establish", id)
		}
	}
}
