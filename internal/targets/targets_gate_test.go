package targets

import (
	"context"
	"reflect"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/config"
)

func TestResolvePropagatesAndOverridesGatePolicy(t *testing.T) {
	cfg, err := config.Parse([]byte(`
[defaults]
auto_review_authors = ["@owner", "@collaborator"]
external_pr_trigger = "comment"

[[targets]]
org = "my-org"

[[targets]]
repo = "my-org/beta"
auto_review_authors = ["@owner", "friend-contrib"]
external_pr_trigger = "ci_or_comment"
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
		t.Fatalf("len(got) = %d, want 2: %+v", len(got), got)
	}
	alpha, beta := got[0], got[1]
	if !alpha.AutoReviewGated || !reflect.DeepEqual(alpha.AutoReviewAuthors, []string{"@owner", "@collaborator"}) || alpha.ExternalPRTrigger != config.ExternalPRTriggerComment {
		t.Errorf("alpha = %+v, want inherited org gate policy", alpha)
	}
	if !beta.AutoReviewGated || !reflect.DeepEqual(beta.AutoReviewAuthors, []string{"@owner", "friend-contrib"}) || beta.ExternalPRTrigger != config.ExternalPRTriggerCIOrComment {
		t.Errorf("beta = %+v, want explicit repo gate override", beta)
	}
}
