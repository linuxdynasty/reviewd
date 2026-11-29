package config

import (
	"strings"
	"testing"
)

func TestParseStatusAndIgnoreDefaultsAndOverrides(t *testing.T) {
	cfg, err := Parse([]byte(minimalOrg))
	if err != nil {
		t.Fatalf("Parse(minimal) error = %v", err)
	}
	if cfg.Defaults.PublishStatus {
		t.Error("PublishStatus = true, want false by default")
	}
	if cfg.Defaults.StatusContext != "reviewd" {
		t.Errorf("StatusContext = %q, want reviewd", cfg.Defaults.StatusContext)
	}
	if len(cfg.Defaults.WaitForChecksIgnore) != 0 {
		t.Errorf("WaitForChecksIgnore = %v, want empty by default", cfg.Defaults.WaitForChecksIgnore)
	}

	src := `
[defaults]
publish_status = true
status_context = "reviewd/muse"
wait_for_checks_ignore = ["verify-reproducibility", "Cloudflare Pages"]
` + minimalOrg
	cfg, err = Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse(overrides) error = %v", err)
	}
	if !cfg.Defaults.PublishStatus || cfg.Defaults.StatusContext != "reviewd/muse" {
		t.Errorf("status defaults = %+v", cfg.Defaults)
	}
	if len(cfg.Defaults.WaitForChecksIgnore) != 2 || cfg.Defaults.WaitForChecksIgnore[0] != "verify-reproducibility" {
		t.Errorf("WaitForChecksIgnore = %v", cfg.Defaults.WaitForChecksIgnore)
	}
}

func TestParseRejectsInvalidStatusAndIgnoreConfig(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		wantErr string
	}{
		{
			name:    "empty status_context",
			src:     "[defaults]\npublish_status = true\nstatus_context = \"   \"\n" + minimalOrg,
			wantErr: "status_context",
		},
		{
			name:    "whitespace in status_context",
			src:     "[defaults]\npublish_status = true\nstatus_context = \"review d\"\n" + minimalOrg,
			wantErr: "status_context",
		},
		{
			name:    "blank entry in wait_for_checks_ignore",
			src:     "[defaults]\nwait_for_checks_ignore = [\"ok\", \"  \"]\n" + minimalOrg,
			wantErr: "wait_for_checks_ignore",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.src))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Parse() error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}
