package config

import (
	"strings"
	"testing"
)

func TestWaitForChecksScopeDefaultsAndOverrides(t *testing.T) {
	cfg, err := Parse([]byte(minimalOrg))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if cfg.Defaults.WaitForChecksScope != WaitForChecksScopeAll {
		t.Fatalf("Defaults.WaitForChecksScope = %q, want %q", cfg.Defaults.WaitForChecksScope, WaitForChecksScopeAll)
	}
	if eff := cfg.Effective(cfg.Targets[0]); eff.WaitForChecksScope != WaitForChecksScopeAll {
		t.Fatalf("Effective().WaitForChecksScope = %q, want %q", eff.WaitForChecksScope, WaitForChecksScopeAll)
	}

	raw := []byte(`
[defaults]
wait_for_checks_scope = "proof"

[[targets]]
org = "my-org"

[[targets]]
repo = "my-org/strict"
wait_for_checks_scope = "all"
`)
	cfg, err = Parse(raw)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if eff := cfg.Effective(cfg.Targets[0]); eff.WaitForChecksScope != WaitForChecksScopeProof {
		t.Errorf("org Effective().WaitForChecksScope = %q, want %q", eff.WaitForChecksScope, WaitForChecksScopeProof)
	}
	if eff := cfg.Effective(cfg.Targets[1]); eff.WaitForChecksScope != WaitForChecksScopeAll {
		t.Errorf("repo Effective().WaitForChecksScope = %q, want %q", eff.WaitForChecksScope, WaitForChecksScopeAll)
	}

	// Zero-value Config.Effective defaults empty WaitForChecksScope to "all".
	var zero Config
	if eff := zero.Effective(Target{Repo: "o/r"}); eff.WaitForChecksScope != WaitForChecksScopeAll {
		t.Errorf("zero Config.Effective().WaitForChecksScope = %q, want %q", eff.WaitForChecksScope, WaitForChecksScopeAll)
	}
}

func TestWaitForChecksScopeValidationRejectsInvalidValues(t *testing.T) {
	cases := []struct {
		name    string
		toml    string
		wantErr string
	}{
		{
			name:    "invalid defaults value",
			toml:    "[defaults]\nwait_for_checks_scope = \"required\"\n[[targets]]\nrepo = \"o/r\"\n",
			wantErr: "defaults.wait_for_checks_scope",
		},
		{
			name:    "empty defaults value",
			toml:    "[defaults]\nwait_for_checks_scope = \"\"\n[[targets]]\nrepo = \"o/r\"\n",
			wantErr: "defaults.wait_for_checks_scope",
		},
		{
			name:    "invalid target value",
			toml:    "[[targets]]\nrepo = \"o/r\"\nwait_for_checks_scope = \"docs\"\n",
			wantErr: "wait_for_checks_scope",
		},
		{
			name:    "typo in key is unknown field",
			toml:    "[defaults]\nwait_for_check_scope = \"proof\"\n[[targets]]\nrepo = \"o/r\"\n",
			wantErr: "wait_for_check_scope",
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
