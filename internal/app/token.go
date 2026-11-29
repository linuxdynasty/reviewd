package app

import (
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"os"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/config"
	"github.com/linuxdynasty/reviewd/internal/github"
)

// resolveToken returns the GitHub token: the environment variable named by
// token_env if it is set, else the contents of token_file. The file must not be
// readable by other users. No error text contains the token.
func resolveToken(cfg *config.Config, o Options) (string, error) {
	if v := strings.TrimSpace(o.Getenv(cfg.Defaults.TokenEnv)); v != "" {
		return v, nil
	}
	path := cfg.TokenFilePath(o.Home)
	if path == "" {
		return "", fmt.Errorf("environment variable %s is not set; it must hold a GitHub token (or set token_file)", cfg.Defaults.TokenEnv)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("token file: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("token file %s has permissions %04o; other users could read it, so run: chmod 600 %s",
			path, info.Mode().Perm(), path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("token file: %w", err)
	}
	if v := strings.TrimSpace(string(b)); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("token file %s is empty", path)
}

// resolveAppAuth reads the GitHub App private key PEM file (requiring mode
// 0600 or stricter), builds a github.AppAuth, and returns the key's base64 DER
// body for registration in log and posting guards (excluding the BEGIN/END
// armor text so ordinary prose mentioning "private key" does not false-positive).
// Error text never echoes the private key contents.
func resolveAppAuth(cfg *config.Config, o Options) (*github.AppAuth, string, error) {
	path := cfg.GitHubAppPrivateKeyPath(o.Home)
	if path == "" {
		return nil, "", fmt.Errorf("github_app_private_key_file is not set")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", fmt.Errorf("GitHub App private key file: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, "", fmt.Errorf("GitHub App private key file %s has permissions %04o; other users could read it, so run: chmod 600 %s",
			path, info.Mode().Perm(), path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("GitHub App private key file: %w", err)
	}
	if strings.TrimSpace(string(b)) == "" {
		return nil, "", fmt.Errorf("GitHub App private key file %s is empty", path)
	}
	auth, err := github.NewAppAuth(o.APIBase, cfg.Defaults.GitHubAppID, b, nil)
	if err != nil {
		return nil, "", err
	}
	return auth, pemBodySecret(b), nil
}

// pemBodySecret returns the base64-encoded DER payload of the first PEM block.
func pemBodySecret(pemBytes []byte) string {
	block, _ := pem.Decode(pemBytes)
	if block == nil || len(block.Bytes) == 0 {
		return strings.TrimSpace(string(pemBytes))
	}
	return base64.StdEncoding.EncodeToString(block.Bytes)
}

// matchesAppUser reports whether want matches a GitHub App's slug or its bot
// login ("<slug>[bot]").
func matchesAppUser(want, slug string) bool {
	return strings.EqualFold(want, slug) || strings.EqualFold(want, slug+"[bot]")
}

// targetOwners returns the distinct GitHub owners (organizations or users)
// referenced by cfg.Targets in configuration order.
func targetOwners(cfg *config.Config) []string {
	seen := make(map[string]bool, len(cfg.Targets))
	var out []string
	for _, t := range cfg.Targets {
		owner := t.Org
		if owner == "" {
			owner, _, _ = strings.Cut(t.Repo, "/")
		}
		key := strings.ToLower(owner)
		if owner == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, owner)
	}
	return out
}
