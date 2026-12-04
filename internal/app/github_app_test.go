package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxdynasty/reviewd/internal/config"
)

const testAppInstallToken = "ghs_AppInstallSecretToken88QmN4vT7bKd02"

func writeTestPEM(t *testing.T, mode os.FileMode) (string, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey() error = %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
	path := filepath.Join(t.TempDir(), "app.pem")
	if err := os.WriteFile(path, pemBytes, mode); err != nil {
		t.Fatal(err)
	}
	return path, pemBytes
}

type fakeAppGitHub struct {
	t       *testing.T
	srv     *httptest.Server
	baseSHA string
	headSHA string
	slug    string

	mu        sync.Mutex
	reviews   []map[string]any
	repoAuths []string
}

func newFakeAppGitHub(t *testing.T, baseSHA, headSHA string) *fakeAppGitHub {
	t.Helper()
	g := &fakeAppGitHub{t: t, baseSHA: baseSHA, headSHA: headSHA, slug: "my-reviewd-bot"}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeAppGitHub) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	auth := r.Header.Get("Authorization")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/app":
		if !strings.HasPrefix(auth, "Bearer eyJ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprintf(w, `{"id":4242,"slug":%q}`, g.slug)
	case r.Method == http.MethodGet && r.URL.Path == "/app/installations":
		if !strings.HasPrefix(auth, "Bearer eyJ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `[{"id":501,"account":{"login":"o"}}]`)
	case r.Method == http.MethodPost && r.URL.Path == "/app/installations/501/access_tokens":
		if !strings.HasPrefix(auth, "Bearer eyJ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		fmt.Fprintf(w, `{"token":%q,"expires_at":%q}`, testAppInstallToken, exp)
	case r.Method == http.MethodGet && r.URL.Path == "/installation/repositories":
		g.repoAuths = append(g.repoAuths, auth)
		fmt.Fprint(w, `{"total_count":1,"repositories":[{"full_name":"o/r","archived":false,"fork":false}]}`)
	case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r":
		g.repoAuths = append(g.repoAuths, auth)
		fmt.Fprint(w, `{"full_name":"o/r","default_branch":"main"}`)
	case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/pulls":
		g.repoAuths = append(g.repoAuths, auth)
		fmt.Fprintf(w, `[{"number":7,"title":"feat: app","draft":false,"head":{"sha":%q},"base":{"ref":"main"},"user":{"login":"author"}}]`, g.headSHA)
	case r.URL.Path == "/repos/o/r/pulls/7" && strings.Contains(r.Header.Get("Accept"), "diff"):
		g.repoAuths = append(g.repoAuths, auth)
		fmt.Fprint(w, "diff --git a/a.go b/a.go\n--- a/a.go\n+++ a/a.go\n@@ -1 +1,2 @@\n package a\n+var added = 2\n")
	case r.URL.Path == "/repos/o/r/pulls/7":
		g.repoAuths = append(g.repoAuths, auth)
		fmt.Fprintf(w, `{"number":7,"state":"open","merged":false,"title":"feat: app","body":"body","changed_files":1,"additions":1,"deletions":0,"head":{"sha":%q,"repo":{"id":9,"full_name":"o/r"}},"base":{"sha":%q,"ref":"main","repo":{"id":9,"full_name":"o/r"}},"user":{"login":"author"}}`, g.headSHA, g.baseSHA)
	case r.URL.Path == "/repos/o/r/pulls/7/files":
		g.repoAuths = append(g.repoAuths, auth)
		fmt.Fprint(w, `[{"filename":"a.go","status":"modified","additions":1,"deletions":0,"patch":"@@ -1 +1,2 @@\n package a\n+var added = 2"}]`)
	case strings.HasSuffix(r.URL.Path, "/check-runs"):
		g.repoAuths = append(g.repoAuths, auth)
		fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
	case strings.HasSuffix(r.URL.Path, "/actions/runs"):
		g.repoAuths = append(g.repoAuths, auth)
		fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
	case r.URL.Path == "/repos/o/r/pulls/7/comments":
		g.repoAuths = append(g.repoAuths, auth)
		fmt.Fprint(w, `[]`)
	case r.URL.Path == "/repos/o/r/pulls/7/reviews" && r.Method == http.MethodGet:
		g.repoAuths = append(g.repoAuths, auth)
		fmt.Fprint(w, `[]`)
	case r.URL.Path == "/repos/o/r/pulls/7/reviews" && r.Method == http.MethodPost:
		g.repoAuths = append(g.repoAuths, auth)
		var body map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		g.reviews = append(g.reviews, body)
		fmt.Fprint(w, `{"id":888}`)
	case r.URL.Path == "/repos/o/r/issues/7/reactions" && r.Method == http.MethodPost:
		g.repoAuths = append(g.repoAuths, auth)
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":1}`)
	default:
		g.t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		http.NotFound(w, r)
	}
}

func appTestConfig(t *testing.T, state, pemPath, extra, targets string) *config.Config {
	t.Helper()
	src := fmt.Sprintf(`[defaults]
engine = "echo"
github_app_id = 4242
github_app_private_key_file = %q
state_dir = %q
%s
%s`, pemPath, state, extra, targets)
	cfg, err := config.Parse([]byte(src))
	if err != nil {
		t.Fatalf("config.Parse() error = %v", err)
	}
	return cfg
}

func TestValidateWithGitHubAppSucceedsAndRejectsBadPEMOrMissingInstall(t *testing.T) {
	remote, base, head := gitRemote(t)
	gh := newFakeAppGitHub(t, base, head)
	pemPath, _ := writeTestPEM(t, 0o600)
	opts := Options{
		Home:      t.TempDir(),
		Getenv:    func(string) string { return "" },
		APIBase:   gh.srv.URL,
		RemoteURL: func(string) string { return "file://" + remote },
		LookPath:  func(n string) (string, error) { return "/usr/bin/" + n, nil },
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	cfg := appTestConfig(t, t.TempDir(), pemPath, "", "[[targets]]\norg = \"o\"\n")
	rep := Validate(context.Background(), cfg, opts)
	if !rep.OK() {
		t.Fatalf("Validate() failed on valid GitHub App config:\n%s", rep)
	}
	if !strings.Contains(rep.String(), "GitHub App: my-reviewd-bot (id 4242)") {
		t.Errorf("Validate() report missing expected App line:\n%s", rep)
	}
	if strings.Contains(rep.String(), testAppInstallToken) {
		t.Errorf("Validate() report leaked installation token:\n%s", rep)
	}

	// Reject 0644 .pem file.
	openPEM, pemBytes := writeTestPEM(t, 0o644)
	openCfg := appTestConfig(t, t.TempDir(), openPEM, "", "[[targets]]\norg = \"o\"\n")
	openRep := Validate(context.Background(), openCfg, opts)
	if openRep.OK() || !strings.Contains(openRep.String(), "permissions") {
		t.Errorf("Validate() with 0644 PEM:\n%s", openRep)
	}
	if strings.Contains(openRep.String(), string(pemBytes[:32])) {
		t.Error("Validate() leaked PEM content")
	}

	// Missing target owner installation fails validate.
	missingCfg := appTestConfig(t, t.TempDir(), pemPath, "", "[[targets]]\nrepo = \"uninstalled-org/repo\"\n")
	missingRep := Validate(context.Background(), missingCfg, opts)
	if missingRep.OK() || !strings.Contains(missingRep.String(), "uninstalled-org") {
		t.Errorf("Validate() with missing installation:\n%s", missingRep)
	}
}

func TestAppNewAndOnceWithGitHubAppAuthAndRedaction(t *testing.T) {
	remote, base, head := gitRemote(t)
	gh := newFakeAppGitHub(t, base, head)
	pemPath, _ := writeTestPEM(t, 0o600)

	var logBuf bytes.Buffer
	opts := Options{
		Home:      t.TempDir(),
		Getenv:    func(string) string { return "" },
		APIBase:   gh.srv.URL,
		RemoteURL: func(string) string { return "file://" + remote },
		LookPath:  func(n string) (string, error) { return "/usr/bin/" + n, nil },
		Log:       slog.New(slog.NewTextHandler(&logBuf, nil)),
	}

	// github_user matches slug, slug[bot], or empty; wrong value is rejected.
	for _, user := range []string{"", `github_user = "my-reviewd-bot"`, `github_user = "my-reviewd-bot[bot]"`} {
		cfg := appTestConfig(t, t.TempDir(), pemPath, user, "[[targets]]\norg = \"o\"\n")
		a, err := New(context.Background(), cfg, opts)
		if err != nil {
			t.Fatalf("New(user=%q) error = %v", user, err)
		}
		a.Close()
	}
	badUserCfg := appTestConfig(t, t.TempDir(), pemPath, `github_user = "wrong-bot"`, "[[targets]]\norg = \"o\"\n")
	if _, err := New(context.Background(), badUserCfg, opts); err == nil || !strings.Contains(err.Error(), "wrong-bot") {
		t.Errorf("New(wrong github_user) error = %v, want mismatch error", err)
	}

	// Full review cycle uses installation token and sets Self = slug[bot].
	cfg := appTestConfig(t, t.TempDir(), pemPath, "", "[[targets]]\norg = \"o\"\n")
	a, err := New(context.Background(), cfg, opts)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer a.Close()

	st, err := a.Once(context.Background())
	if err != nil {
		t.Fatalf("Once() error = %v", err)
	}
	if st.Repos != 1 || st.Reviewed != 1 || st.Failed != 0 {
		t.Fatalf("stats = %+v, want 1 reviewed", st)
	}
	gh.mu.Lock()
	if len(gh.reviews) != 1 {
		t.Errorf("posted %d reviews, want 1", len(gh.reviews))
	}
	for _, h := range gh.repoAuths {
		if h != "Bearer "+testAppInstallToken {
			t.Errorf("repo endpoint auth = %q, want installation token", h)
		}
	}
	gh.mu.Unlock()

	// Engine leaking the minted installation token must never be posted or logged.
	bin := filepath.Join(t.TempDir(), "muse")
	script := "#!/bin/sh\necho '{\"verdict\":\"leaked " + testAppInstallToken + "\",\"proof_tier\":\"unit\",\"summary\":[],\"proof\":[{\"requirement\":\"focused-tests\",\"status\":\"satisfied\",\"evidence\":\"go test ./... passed\"}],\"not_checked\":[],\"findings\":[]}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	leakOpts := opts
	leakOpts.LookPath = func(n string) (string, error) {
		if n == "muse" {
			return bin, nil
		}
		return "/usr/bin/" + n, nil
	}
	leakCfg := appTestConfig(t, t.TempDir(), pemPath, "", "[[targets]]\norg = \"o\"\n")
	leakCfg.Defaults.Engine = "muse"
	la, err := New(context.Background(), leakCfg, leakOpts)
	if err != nil {
		t.Fatalf("New(leak) error = %v", err)
	}
	defer la.Close()
	lst, _ := la.Once(context.Background())
	if lst.Failed != 1 || lst.Reviewed != 0 {
		t.Errorf("leak stats = %+v, want failed=1 reviewed=0", lst)
	}
	if strings.Contains(logBuf.String(), "AppInstallSecretToken") {
		t.Errorf("logs leaked installation token:\n%s", logBuf.String())
	}
}

func TestAppPrivateKeyIsWithheldFromReviewsAndLogs(t *testing.T) {
	remote, baseSHA, headSHA := gitRemote(t)
	gh := newFakeAppGitHub(t, baseSHA, headSHA)
	pemPath, pemBytes := writeTestPEM(t, 0o600)
	pemLines := strings.Split(strings.TrimSpace(string(pemBytes)), "\n")
	if len(pemLines) < 5 {
		t.Fatalf("unexpected short PEM (%d lines)", len(pemLines))
	}
	middleLine := pemLines[len(pemLines)/2]

	runCase := func(name, script string, wantReviewed, wantFailed int) string {
		t.Helper()
		bin := filepath.Join(t.TempDir(), "muse")
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		var logBuf bytes.Buffer
		opts := Options{
			Home:      t.TempDir(),
			Getenv:    func(string) string { return "" },
			APIBase:   gh.srv.URL,
			RemoteURL: func(string) string { return "file://" + remote },
			LookPath: func(n string) (string, error) {
				if n == "muse" {
					return bin, nil
				}
				return "/usr/bin/" + n, nil
			},
			Log: slog.New(slog.NewTextHandler(&logBuf, nil)),
		}
		cfg := appTestConfig(t, t.TempDir(), pemPath, "", "[[targets]]\norg = \"o\"\n")
		cfg.Defaults.Engine = "muse"
		a, err := New(context.Background(), cfg, opts)
		if err != nil {
			t.Fatalf("%s: New() error = %v", name, err)
		}
		defer a.Close()
		st, _ := a.Once(context.Background())
		if st.Reviewed != wantReviewed || st.Failed != wantFailed {
			t.Errorf("%s: stats = %+v, want reviewed=%d failed=%d", name, st, wantReviewed, wantFailed)
		}
		return logBuf.String()
	}

	// 1. Verbatim PEM echoed in JSON verdict must be refused and never logged.
	logs := runCase("verbatim-pem-json",
		"#!/bin/sh\nprintf '{\"verdict\":\"leaked %s\",\"proof_tier\":\"unit\",\"summary\":[],\"proof\":[{\"requirement\":\"focused-tests\",\"status\":\"satisfied\",\"evidence\":\"go test ./... passed\"}],\"not_checked\":[],\"findings\":[]}\\n' '"+middleLine+"'\n",
		0, 1)
	if strings.Contains(logs, middleLine) {
		t.Errorf("logs leaked PEM line in JSON case:\n%s", logs)
	}

	// 2. Malformed non-JSON engine output echoing the full PEM must be withheld from logs.
	logs = runCase("malformed-pem-stdout",
		"#!/bin/sh\ncat '"+pemPath+"'\n",
		0, 1)
	if strings.Contains(logs, middleLine) {
		t.Errorf("logs leaked PEM line in malformed output case:\n%s", logs)
	}
	gh.mu.Lock()
	if len(gh.reviews) != 0 {
		t.Errorf("posted %d reviews across leak cases, want 0", len(gh.reviews))
	}
	gh.mu.Unlock()

	// 3. Negative control: normal review prose mentioning "RSA private key" must post cleanly.
	runCase("normal-prose-control",
		"#!/bin/sh\necho '{\"verdict\":\"Validates RSA private key permissions cleanly.\",\"proof_tier\":\"unit\",\"summary\":[],\"proof\":[{\"requirement\":\"focused-tests\",\"status\":\"satisfied\",\"evidence\":\"go test ./... passed\"}],\"not_checked\":[],\"findings\":[]}'\n",
		1, 0)
	gh.mu.Lock()
	if len(gh.reviews) != 1 {
		t.Errorf("normal prose control posted %d reviews, want 1", len(gh.reviews))
	}
	gh.mu.Unlock()
}
