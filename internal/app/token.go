package app

import (
	"fmt"
	"os"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/config"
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
