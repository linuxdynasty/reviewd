package config

import (
	"strings"
	"testing"
)

func TestGitHubAppConfigParsesAndExpandsKeyPath(t *testing.T) {
	src := `
[defaults]
github_app_id = 123456
github_app_private_key_file = "~/.config/reviewd/app.pem"

[[targets]]
org = "your-org"
`
	cfg, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if !cfg.UsesGitHubApp() {
		t.Error("UsesGitHubApp() = false, want true")
	}
	if cfg.Defaults.GitHubAppID != 123456 {
		t.Errorf("GitHubAppID = %d, want 123456", cfg.Defaults.GitHubAppID)
	}
	if got := cfg.GitHubAppPrivateKeyPath("/home/u"); got != "/home/u/.config/reviewd/app.pem" {
		t.Errorf("GitHubAppPrivateKeyPath() = %q, want ~ expanded", got)
	}

	absSrc := `
[defaults]
github_app_id = 42
github_app_private_key_file = "/etc/reviewd/app.pem"

[[targets]]
repo = "your-user/your-repo"
`
	absCfg, err := Parse([]byte(absSrc))
	if err != nil {
		t.Fatalf("Parse(abs) error = %v", err)
	}
	if got := absCfg.GitHubAppPrivateKeyPath("/home/u"); got != "/etc/reviewd/app.pem" {
		t.Errorf("GitHubAppPrivateKeyPath(abs) = %q, want unchanged absolute path", got)
	}
}

func TestPATConfigDoesNotUseGitHubApp(t *testing.T) {
	cfg, err := Parse([]byte(minimalOrg))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if cfg.UsesGitHubApp() {
		t.Error("UsesGitHubApp() = true by default, want false")
	}
	if got := cfg.GitHubAppPrivateKeyPath("/home/u"); got != "" {
		t.Errorf("GitHubAppPrivateKeyPath() = %q, want empty", got)
	}
}

func TestGitHubAppConfigRejectsInvalidCombinations(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		wantErr string
	}{
		{
			name:    "app id without private key file",
			src:     "[defaults]\ngithub_app_id = 123\n" + minimalOrg,
			wantErr: "github_app_private_key_file",
		},
		{
			name:    "private key file without app id",
			src:     "[defaults]\ngithub_app_private_key_file = \"/etc/reviewd/app.pem\"\n" + minimalOrg,
			wantErr: "github_app_id",
		},
		{
			name:    "negative app id",
			src:     "[defaults]\ngithub_app_id = -5\ngithub_app_private_key_file = \"/etc/reviewd/app.pem\"\n" + minimalOrg,
			wantErr: "github_app_id",
		},
		{
			name:    "negative app id alone",
			src:     "[defaults]\ngithub_app_id = -1\n" + minimalOrg,
			wantErr: "github_app_id",
		},
		{
			name:    "relative private key file",
			src:     "[defaults]\ngithub_app_id = 123\ngithub_app_private_key_file = \"relative/app.pem\"\n" + minimalOrg,
			wantErr: "github_app_private_key_file",
		},
		{
			name:    "tilde alone as private key file",
			src:     "[defaults]\ngithub_app_id = 123\ngithub_app_private_key_file = \"~\"\n" + minimalOrg,
			wantErr: "github_app_private_key_file",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.src))
			if err == nil {
				t.Fatalf("Parse() succeeded, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Parse() error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}
