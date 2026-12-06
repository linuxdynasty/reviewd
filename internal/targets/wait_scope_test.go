package targets

import (
	"context"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/config"
)

func TestResolvePropagatesAndOverridesWaitForChecksScope(t *testing.T) {
	cfg, err := config.Parse([]byte(`
[defaults]
wait_for_checks_scope = "proof"

[[targets]]
org = "my-org"

[[targets]]
repo = "my-org/beta"
wait_for_checks_scope = "all"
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
	if got[0].WaitForChecksScope != config.WaitForChecksScopeProof {
		t.Errorf("alpha.WaitForChecksScope = %q, want %q", got[0].WaitForChecksScope, config.WaitForChecksScopeProof)
	}
	if got[1].WaitForChecksScope != config.WaitForChecksScopeAll {
		t.Errorf("beta.WaitForChecksScope = %q, want %q", got[1].WaitForChecksScope, config.WaitForChecksScopeAll)
	}
}
