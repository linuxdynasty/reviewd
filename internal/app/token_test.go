package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTokenFileIsUsedWhenTheEnvironmentHasNone(t *testing.T) {
	e := newEnv(t)
	e.opts.Getenv = func(string) string { return "" }
	tokenPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenPath, []byte("  "+testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(t, e.state, "token_file = \""+tokenPath+"\"")
	a, err := New(context.Background(), cfg, e.opts)
	if err != nil {
		t.Fatalf("New() with a token file error = %v", err)
	}
	defer a.Close()
	if _, err := a.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, h := range e.gh.authSeen {
		if h != "Bearer "+testToken {
			t.Errorf("Authorization = %q, want the trimmed file contents", h)
		}
	}
}

func TestEnvironmentTokenBeatsTheTokenFile(t *testing.T) {
	e := newEnv(t)
	tokenPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenPath, []byte("ghp_from_the_file"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(t, e.state, "token_file = \""+tokenPath+"\"")
	a, err := New(context.Background(), cfg, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, h := range e.gh.authSeen {
		if h != "Bearer "+testToken {
			t.Errorf("Authorization = %q, want the environment token", h)
		}
	}
}

func TestTokenFileProblemsAreRefusedWithoutEchoingTheToken(t *testing.T) {
	dir := t.TempDir()
	open := filepath.Join(dir, "open")
	if err := os.WriteFile(open, []byte(testToken), 0o644); err != nil {
		t.Fatal(err)
	}
	group := filepath.Join(dir, "group")
	if err := os.WriteFile(group, []byte(testToken), 0o640); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ path, want string }{
		"readable by others": {open, "permissions"},
		"readable by group":  {group, "permissions"},
		"empty":              {empty, "empty"},
		"missing":            {filepath.Join(dir, "absent"), "absent"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.opts.Getenv = func(string) string { return "" }
			_, err := New(context.Background(), testConfig(t, e.state, "token_file = \""+tc.path+"\""), e.opts)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), testToken) {
				t.Errorf("New() error = %v, want a refusal mentioning %q and no token", err, tc.want)
			}
			rep := Validate(context.Background(), testConfig(t, e.state, "token_file = \""+tc.path+"\""), e.opts)
			if rep.OK() || strings.Contains(rep.String(), testToken) {
				t.Errorf("Validate():\n%s", rep)
			}
		})
	}
}
