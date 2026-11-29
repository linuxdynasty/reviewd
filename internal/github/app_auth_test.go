package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func generateTestRSAKey(t *testing.T) (*rsa.PrivateKey, []byte, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey() error = %v", err)
	}
	pkcs1 := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
	der8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("x509.MarshalPKCS8PrivateKey() error = %v", err)
	}
	pkcs8 := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: der8,
	})
	return key, pkcs1, pkcs8
}

func verifyJWT(t *testing.T, token string, pub *rsa.PublicKey, wantIss string, now time.Time) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt has %d parts, want 3", len(parts))
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode header: %v", err)
	}
	var hdr map[string]string
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	if hdr["alg"] != "RS256" || hdr["typ"] != "JWT" {
		t.Errorf("jwt header = %v, want alg=RS256 typ=JWT", hdr)
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	var claims struct {
		IAT int64  `json:"iat"`
		EXP int64  `json:"exp"`
		ISS string `json:"iss"`
	}
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if claims.ISS != wantIss {
		t.Errorf("iss = %q, want %q", claims.ISS, wantIss)
	}
	if wantIAT := now.Add(-60 * time.Second).Unix(); claims.IAT != wantIAT {
		t.Errorf("iat = %d, want %d", claims.IAT, wantIAT)
	}
	if wantEXP := now.Add(9 * time.Minute).Unix(); claims.EXP != wantEXP {
		t.Errorf("exp = %d, want %d", claims.EXP, wantEXP)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		t.Errorf("rsa.VerifyPKCS1v15() failed: %v", err)
	}
}

func TestAppAuthSignsValidRS256JWTForPKCS1AndPKCS8(t *testing.T) {
	key, pkcs1, pkcs8 := generateTestRSAKey(t)
	fixed := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

	for name, pemData := range map[string][]byte{"PKCS1": pkcs1, "PKCS8": pkcs8} {
		t.Run(name, func(t *testing.T) {
			auth, err := NewAppAuth("https://api.example.test", 98765, pemData, nil)
			if err != nil {
				t.Fatalf("NewAppAuth(%s) error = %v", name, err)
			}
			auth.now = func() time.Time { return fixed }
			jwt, err := auth.SignJWT()
			if err != nil {
				t.Fatalf("SignJWT() error = %v", err)
			}
			verifyJWT(t, jwt, &key.PublicKey, "98765", fixed)
		})
	}
}

func TestNewAppAuthRejectsBadInputs(t *testing.T) {
	_, pkcs1, _ := generateTestRSAKey(t)
	if _, err := NewAppAuth("https://api.example.test", 0, pkcs1, nil); err == nil {
		t.Error("NewAppAuth with appID=0 succeeded, want error")
	}
	if _, err := NewAppAuth("https://api.example.test", 1, []byte("not a pem"), nil); err == nil {
		t.Error("NewAppAuth with garbage PEM succeeded, want error")
	}
}

func TestAppAuthVerifyAppAndTokenLifecycle(t *testing.T) {
	key, pkcs1, _ := generateTestRSAKey(t)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	curNow := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	var installCalls, mintCalls atomic.Int32
	var mintedOther atomic.Bool
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHdr := r.Header.Get("Authorization")
		jwt, ok := strings.CutPrefix(authHdr, "Bearer ")
		if !ok {
			t.Errorf("missing Bearer auth header on %s", r.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		verifyJWT(t, jwt, &key.PublicKey, "777", curNow())

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/app":
			fmt.Fprint(w, `{"id":777,"slug":"my-reviewd-app"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/app/installations":
			installCalls.Add(1)
			if r.URL.Query().Get("page") == "" {
				w.Header().Set("Link", fmt.Sprintf(`<%s/app/installations?per_page=100&page=2>; rel="next"`, srvURL))
				fmt.Fprint(w, `[{"id":101,"account":{"login":"unrequested-org"}}]`)
			} else {
				fmt.Fprint(w, `[{"id":202,"account":{"login":"Target-Org"}}]`)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/app/installations/101/access_tokens":
			mintedOther.Store(true)
			w.WriteHeader(http.StatusForbidden)
		case r.Method == http.MethodPost && r.URL.Path == "/app/installations/202/access_tokens":
			n := mintCalls.Add(1)
			exp := curNow().Add(60 * time.Minute).UTC().Format(time.RFC3339)
			fmt.Fprintf(w, `{"token":"ghs_target_token_%d","expires_at":%q}`, n, exp)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	auth, err := NewAppAuth(srv.URL, 777, pkcs1, srv.Client())
	if err != nil {
		t.Fatalf("NewAppAuth() error = %v", err)
	}
	auth.now = curNow
	var seenTokens []string
	auth.OnToken = func(tok string) {
		seenTokens = append(seenTokens, tok)
	}

	slug, err := auth.VerifyApp(context.Background())
	if err != nil || slug != "my-reviewd-app" {
		t.Fatalf("VerifyApp() = %q, %v, want my-reviewd-app", slug, err)
	}

	tok1, err := auth.TokenForOwner(context.Background(), "target-org")
	if err != nil || tok1 != "ghs_target_token_1" {
		t.Fatalf("TokenForOwner(1) = %q, %v", tok1, err)
	}
	if mintedOther.Load() {
		t.Fatal("minted token for unrequested owner")
	}

	// Cached hit while >= 5m remain (advance 54m -> 6m remain).
	advance(54 * time.Minute)
	tokCached, err := auth.TokenForOwner(context.Background(), "TARGET-ORG")
	if err != nil || tokCached != tok1 {
		t.Fatalf("TokenForOwner(cached) = %q, %v, want %q", tokCached, err, tok1)
	}
	if mintCalls.Load() != 1 {
		t.Errorf("mintCalls = %d, want 1 while >= 5m left", mintCalls.Load())
	}

	// Auto-refresh when < 5m remain (advance 2m -> 4m remain).
	advance(2 * time.Minute)
	tok2, err := auth.TokenForOwner(context.Background(), "target-org")
	if err != nil || tok2 != "ghs_target_token_2" {
		t.Fatalf("TokenForOwner(refreshed) = %q, %v, want ghs_target_token_2", tok2, err)
	}
	if mintCalls.Load() != 2 {
		t.Errorf("mintCalls = %d, want 2 after refresh window", mintCalls.Load())
	}
	if installCalls.Load() != 2 {
		t.Errorf("installCalls = %d, want 2 (1 paginated lookup cached across token refresh)", installCalls.Load())
	}
	if len(seenTokens) != 2 || seenTokens[0] != "ghs_target_token_1" || seenTokens[1] != "ghs_target_token_2" {
		t.Errorf("OnToken saw %v, want both minted tokens", seenTokens)
	}

	// Missing owner returns a clear error.
	if _, err := auth.TokenForOwner(context.Background(), "not-installed"); err == nil || !strings.Contains(err.Error(), "not-installed") {
		t.Errorf("TokenForOwner(missing) error = %v, want error naming not-installed", err)
	}
}

func TestAppAuthConcurrentTokenForOwnerUnderRace(t *testing.T) {
	_, pkcs1, _ := generateTestRSAKey(t)
	var mintOrgA, mintOrgB atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/app/installations":
			fmt.Fprint(w, `[{"id":1,"account":{"login":"org-a"}},{"id":2,"account":{"login":"org-b"}}]`)
		case r.Method == http.MethodPost && r.URL.Path == "/app/installations/1/access_tokens":
			n := mintOrgA.Add(1)
			exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			fmt.Fprintf(w, `{"token":"ghs_org_a_%d","expires_at":%q}`, n, exp)
		case r.Method == http.MethodPost && r.URL.Path == "/app/installations/2/access_tokens":
			n := mintOrgB.Add(1)
			exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			fmt.Fprintf(w, `{"token":"ghs_org_b_%d","expires_at":%q}`, n, exp)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	auth, err := NewAppAuth(srv.URL, 10, pkcs1, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	var cbMu sync.Mutex
	var cbTokens []string
	auth.OnToken = func(tok string) {
		cbMu.Lock()
		cbTokens = append(cbTokens, tok)
		cbMu.Unlock()
	}

	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 16; i++ {
		owner := "org-a"
		wantPrefix := "ghs_org_a_"
		if i%2 == 1 {
			owner = "org-b"
			wantPrefix = "ghs_org_b_"
		}
		wg.Add(1)
		go func(owner, wantPrefix string) {
			defer wg.Done()
			tok, err := auth.TokenForOwner(context.Background(), owner)
			if err != nil {
				errs <- err
				return
			}
			if !strings.HasPrefix(tok, wantPrefix) {
				errs <- fmt.Errorf("owner %s got token %q", owner, tok)
			}
		}(owner, wantPrefix)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if mintOrgA.Load() != 1 || mintOrgB.Load() != 1 {
		t.Errorf("mints: org-a=%d org-b=%d, want 1 each (coalesced)", mintOrgA.Load(), mintOrgB.Load())
	}
	if len(cbTokens) != 2 {
		t.Errorf("OnToken calls = %d, want 2", len(cbTokens))
	}
}

func TestClientWithAppAuthSendsPerOwnerInstallationTokens(t *testing.T) {
	_, pkcs1, _ := generateTestRSAKey(t)
	var mu sync.Mutex
	seenAuth := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/app/installations":
			fmt.Fprint(w, `[{"id":11,"account":{"login":"org-one"}},{"id":22,"account":{"login":"user-two"}}]`)
		case r.Method == http.MethodPost && r.URL.Path == "/app/installations/11/access_tokens":
			exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			fmt.Fprintf(w, `{"token":"ghs_token_org_one","expires_at":%q}`, exp)
		case r.Method == http.MethodPost && r.URL.Path == "/app/installations/22/access_tokens":
			exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			fmt.Fprintf(w, `{"token":"ghs_token_user_two","expires_at":%q}`, exp)
		case r.Method == http.MethodGet && r.URL.Path == "/installation/repositories":
			auth := r.Header.Get("Authorization")
			mu.Lock()
			seenAuth[r.URL.Path+":"+auth] = auth
			mu.Unlock()
			switch auth {
			case "Bearer ghs_token_org_one":
				fmt.Fprint(w, `{"total_count":1,"repositories":[{"full_name":"org-one/api","archived":false,"fork":false}]}`)
			case "Bearer ghs_token_user_two":
				fmt.Fprint(w, `{"total_count":1,"repositories":[{"full_name":"user-two/private-repo","archived":false,"fork":false}]}`)
			default:
				w.WriteHeader(http.StatusUnauthorized)
			}
		case r.Method == http.MethodGet && r.URL.Path == "/repos/org-one/api/pulls":
			mu.Lock()
			seenAuth[r.URL.Path] = r.Header.Get("Authorization")
			mu.Unlock()
			fmt.Fprint(w, `[{"number":4,"title":"fix","head":{"sha":"abc"},"base":{"ref":"main"},"user":{"login":"dev"}}]`)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/org-one/api/statuses/abc":
			mu.Lock()
			seenAuth[r.URL.Path] = r.Header.Get("Authorization")
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{}`)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/user-two/private-repo/pulls/9/reviews":
			mu.Lock()
			seenAuth[r.URL.Path] = r.Header.Get("Authorization")
			mu.Unlock()
			fmt.Fprint(w, `{"id":321}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	auth, err := NewAppAuth(srv.URL, 99, pkcs1, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	client := NewWithTokenSource(srv.URL, auth, srv.Client())

	repos1, err := client.ListOrgRepos(context.Background(), "org-one")
	if err != nil || len(repos1) != 1 || repos1[0].FullName != "org-one/api" {
		t.Fatalf("ListOrgRepos(org-one) = %+v, %v", repos1, err)
	}
	repos2, err := client.ListOrgRepos(context.Background(), "user-two")
	if err != nil || len(repos2) != 1 || repos2[0].FullName != "user-two/private-repo" {
		t.Fatalf("ListOrgRepos(user-two) = %+v, %v", repos2, err)
	}
	if _, err := client.ListOpenPRs(context.Background(), "org-one/api"); err != nil {
		t.Fatalf("ListOpenPRs() error = %v", err)
	}
	if err := client.CreateCommitStatus(context.Background(), "org-one/api", "abc", CommitStatus{State: "pending", Context: "reviewd"}); err != nil {
		t.Fatalf("CreateCommitStatus() error = %v", err)
	}
	if id, err := client.CreateReview(context.Background(), "user-two/private-repo", 9, ReviewRequest{CommitSHA: "def", Body: "ok"}); err != nil || id != 321 {
		t.Fatalf("CreateReview() = %d, %v", id, err)
	}

	if got := seenAuth["/repos/org-one/api/pulls"]; got != "Bearer ghs_token_org_one" {
		t.Errorf("ListOpenPRs auth = %q, want org-one token", got)
	}
	if got := seenAuth["/repos/org-one/api/statuses/abc"]; got != "Bearer ghs_token_org_one" {
		t.Errorf("CreateCommitStatus auth = %q, want org-one token", got)
	}
	if got := seenAuth["/repos/user-two/private-repo/pulls/9/reviews"]; got != "Bearer ghs_token_user_two" {
		t.Errorf("CreateReview auth = %q, want user-two token", got)
	}
}

func TestAppAuthRefusesCrossHostPaginationAndScrubsJWTFromErrors(t *testing.T) {
	_, pkcs1, _ := generateTestRSAKey(t)
	var evilHit atomic.Bool
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHit.Store(true)
		fmt.Fprint(w, `[]`)
	}))
	defer evil.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/installations":
			w.Header().Set("Link", fmt.Sprintf(`<%s/steal>; rel="next"`, evil.URL))
			fmt.Fprint(w, `[{"id":1,"account":{"login":"other"}}]`)
		case "/app":
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprintf(w, "reflected: %s", r.Header.Get("Authorization"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	auth, err := NewAppAuth(srv.URL, 55, pkcs1, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.TokenForOwner(context.Background(), "target"); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Errorf("TokenForOwner() error = %v, want cross-host refusal", err)
	}
	if evilHit.Load() {
		t.Error("AppAuth contacted foreign host during pagination")
	}

	_, err = auth.VerifyApp(context.Background())
	if err == nil {
		t.Fatal("VerifyApp() succeeded on 502, want error")
	}
	if strings.Contains(err.Error(), "eyJ") {
		t.Errorf("VerifyApp() error leaks JWT: %v", err)
	}
}
