package targets

import (
	"context"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/config"
)

func TestResolvePropagatesAndOverridesReasoningEffort(t *testing.T) {
	cfg, err := config.Parse([]byte(`
[defaults]
reasoning_effort = "xhigh"

[[targets]]
org = "my-org"

[[targets]]
repo = "my-org/beta"
reasoning_effort = "low"
`))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	lister := fakeLister{orgs: map[string][]Repo{
		"my-org": {
			{FullName: "my-org/alpha"},
			{FullName: "my-org/beta"},
		},
	}}
	got, err := Resolve(context.Background(), cfg, lister)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}
	if got[0].ReasoningEffort != "xhigh" {
		t.Errorf("alpha.ReasoningEffort = %q, want xhigh", got[0].ReasoningEffort)
	}
	if got[1].ReasoningEffort != "low" {
		t.Errorf("beta.ReasoningEffort = %q, want low", got[1].ReasoningEffort)
	}
}
