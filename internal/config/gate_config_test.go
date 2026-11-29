package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestGateConfigDefaultsAndInheritance(t *testing.T) {
	raw := []byte(`
[defaults]
auto_review_authors = ["@owner", "@collaborator"]
external_pr_trigger = "ci_or_comment"
trigger_authors = ["@owner", "trusted-maintainer"]

[[targets]]
org = "my-org"

[[targets]]
repo = "my-org/special"
auto_review_authors = ["@owner", "friend-user"]
external_pr_trigger = "comment"

[[targets]]
repo = "my-org/manual-only"
auto_review_authors = []
trigger_authors = ["@owner"]
`)
	cfg, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	effOrg := cfg.Effective(cfg.Targets[0])
	if !effOrg.AutoReviewGated || !reflect.DeepEqual(effOrg.AutoReviewAuthors, []string{"@owner", "@collaborator"}) {
		t.Errorf("org eff = %+v, want gated [@owner @collaborator]", effOrg)
	}
	if effOrg.ExternalPRTrigger != ExternalPRTriggerCIOrComment {
		t.Errorf("org ExternalPRTrigger = %q, want %q", effOrg.ExternalPRTrigger, ExternalPRTriggerCIOrComment)
	}
	if !reflect.DeepEqual(effOrg.TriggerAuthors, []string{"@owner", "trusted-maintainer"}) {
		t.Errorf("org TriggerAuthors = %v, want [@owner trusted-maintainer]", effOrg.TriggerAuthors)
	}

	effSpecial := cfg.Effective(cfg.Targets[1])
	if !effSpecial.AutoReviewGated || !reflect.DeepEqual(effSpecial.AutoReviewAuthors, []string{"@owner", "friend-user"}) {
		t.Errorf("special eff = %+v, want [@owner friend-user]", effSpecial)
	}
	if effSpecial.ExternalPRTrigger != ExternalPRTriggerComment {
		t.Errorf("special ExternalPRTrigger = %q, want comment", effSpecial.ExternalPRTrigger)
	}
	if !reflect.DeepEqual(effSpecial.TriggerAuthors, []string{"@owner", "trusted-maintainer"}) {
		t.Errorf("special TriggerAuthors = %v, want inherited default", effSpecial.TriggerAuthors)
	}

	effManual := cfg.Effective(cfg.Targets[2])
	if !effManual.AutoReviewGated || len(effManual.AutoReviewAuthors) != 0 {
		t.Errorf("manual eff = %+v, want gated with empty allowlist", effManual)
	}
	if !reflect.DeepEqual(effManual.TriggerAuthors, []string{"@owner"}) {
		t.Errorf("manual TriggerAuthors = %v, want [@owner]", effManual.TriggerAuthors)
	}
}

func TestGateConfigUnsetIsUngatedBackwardsCompatible(t *testing.T) {
	cfg, err := Parse([]byte("[[targets]]\nrepo = \"o/r\"\n"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	eff := cfg.Effective(cfg.Targets[0])
	if eff.AutoReviewGated {
		t.Error("AutoReviewGated = true when unset, want false for backwards compatibility")
	}
	if eff.ExternalPRTrigger != ExternalPRTriggerComment {
		t.Errorf("ExternalPRTrigger = %q, want %q", eff.ExternalPRTrigger, ExternalPRTriggerComment)
	}
	if !reflect.DeepEqual(eff.TriggerAuthors, DefaultTriggerAuthors) {
		t.Errorf("TriggerAuthors = %v, want %v", eff.TriggerAuthors, DefaultTriggerAuthors)
	}
}

func TestGateConfigValidationRejectsInvalidValues(t *testing.T) {
	cases := []struct {
		name    string
		toml    string
		wantErr string
	}{
		{
			name:    "unknown role token in defaults",
			toml:    "[defaults]\nauto_review_authors = [\"@collaobrator\"]\n[[targets]]\nrepo = \"o/r\"\n",
			wantErr: "unknown role token",
		},
		{
			name:    "empty login in target",
			toml:    "[[targets]]\nrepo = \"o/r\"\nauto_review_authors = [\"  \"]\n",
			wantErr: "auto_review_authors[0]",
		},
		{
			name:    "slash in trigger author",
			toml:    "[defaults]\ntrigger_authors = [\"owner/user\"]\n[[targets]]\nrepo = \"o/r\"\n",
			wantErr: "trigger_authors[0]",
		},
		{
			name:    "unknown external_pr_trigger in defaults",
			toml:    "[defaults]\nexternal_pr_trigger = \"label\"\n[[targets]]\nrepo = \"o/r\"\n",
			wantErr: "external_pr_trigger",
		},
		{
			name:    "unknown external_pr_trigger in target",
			toml:    "[[targets]]\nrepo = \"o/r\"\nexternal_pr_trigger = \"auto\"\n",
			wantErr: "external_pr_trigger",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.toml))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Parse() error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}
