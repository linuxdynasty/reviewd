package packet

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

func TestACancelledApplyProofChangesNothing(t *testing.T) {
	src := baseSource()
	src.files = []github.File{{Filename: "apps/console/src/Page.tsx", Status: "modified"}}
	p, dir := build(t, src)
	before, reqs := read(t, dir, "proof.md"), proofreq.IDs(p.ProofRequirements)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.ApplyProof(ctx, consoleRules(t), []string{"Loaded 1 rule."}); !errors.Is(err, context.Canceled) {
		t.Fatalf("ApplyProof() error = %v, want context.Canceled", err)
	}
	if got := read(t, dir, "proof.md"); got != before {
		t.Errorf("proof.md changed:\n%s", got)
	}
	if got := proofreq.IDs(p.ProofRequirements); !slices.Equal(got, reqs) {
		t.Errorf("requirements = %v, want %v unchanged", got, reqs)
	}
}
