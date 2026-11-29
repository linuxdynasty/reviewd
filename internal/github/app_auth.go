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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// tokenRefreshMargin refreshes a cached installation token when less than this
// much lifetime remains, so in-flight fetches and reviews never hit expiry.
const tokenRefreshMargin = 5 * time.Minute

// TokenSource supplies bearer tokens scoped to a GitHub repository owner
// (organization or user login).
type TokenSource interface {
	TokenForOwner(ctx context.Context, owner string) (string, error)
}

type staticTokenSource string

func (s staticTokenSource) TokenForOwner(context.Context, string) (string, error) {
	return string(s), nil
}

type cachedToken struct {
	token     string
	expiresAt time.Time
}

// AppAuth authenticates as a GitHub App using RS256 JWTs and mints short-lived
// per-owner installation tokens on demand. It is safe for concurrent use.
type AppAuth struct {
	// OnToken, if set, is invoked with every freshly minted installation token
	// before it is returned so log and posting guards can register it.
	OnToken func(string)

	baseURL string
	scheme  string
	host    string
	appID   int64
	key     *rsa.PrivateKey
	hc      *http.Client
	now     func() time.Time

	mu            sync.Mutex
	installations map[string]int64
	tokens        map[string]cachedToken
	ownerLocks    map[string]*sync.Mutex
}

// NewAppAuth builds a GitHub App authenticator from a numeric App ID and
// PEM-encoded RSA private key (PKCS#1 or PKCS#8). A nil hc gets a client with
// a 30 second timeout.
func NewAppAuth(baseURL string, appID int64, pemBytes []byte, hc *http.Client) (*AppAuth, error) {
	if appID <= 0 {
		return nil, fmt.Errorf("github: app id %d must be positive", appID)
	}
	key, err := parseRSAPrivateKey(pemBytes)
	if err != nil {
		return nil, err
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	baseURL = strings.TrimRight(baseURL, "/")
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("github: invalid API base URL %q", baseURL)
	}
	return &AppAuth{
		baseURL:       baseURL,
		scheme:        u.Scheme,
		host:          u.Host,
		appID:         appID,
		key:           key,
		hc:            hc,
		now:           time.Now,
		installations: map[string]int64{},
		tokens:        map[string]cachedToken{},
		ownerLocks:    map[string]*sync.Mutex{},
	}, nil
}

// parseRSAPrivateKey decodes a PKCS#1 or PKCS#8 PEM RSA private key. Error
// messages never include the PEM bytes.
func parseRSAPrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("github: private key file is not valid PEM")
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("github: parse PKCS#1 private key: %w", err)
		}
		return key, nil
	case "PRIVATE KEY":
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("github: parse PKCS#8 private key: %w", err)
		}
		key, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("github: PKCS#8 private key is %T, want RSA", parsed)
		}
		return key, nil
	default:
		return nil, fmt.Errorf("github: unsupported private key PEM block %q", block.Type)
	}
}

// SignJWT creates a short-lived RS256 JWT for this GitHub App.
func (a *AppAuth) SignJWT() (string, error) {
	return a.signJWT(a.now())
}

func (a *AppAuth) signJWT(now time.Time) (string, error) {
	const header = `{"alg":"RS256","typ":"JWT"}`
	claims := struct {
		IAT int64  `json:"iat"`
		EXP int64  `json:"exp"`
		ISS string `json:"iss"`
	}{
		IAT: now.Add(-60 * time.Second).Unix(),
		EXP: now.Add(9 * time.Minute).Unix(),
		ISS: strconv.FormatInt(a.appID, 10),
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("github: encode jwt claims: %w", err)
	}
	input := base64.RawURLEncoding.EncodeToString([]byte(header)) + "." +
		base64.RawURLEncoding.EncodeToString(payload)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("github: sign jwt: %w", err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// VerifyApp calls GET /app authenticated with a fresh JWT and returns the app's
// slug.
func (a *AppAuth) VerifyApp(ctx context.Context) (string, error) {
	var out struct {
		Slug string `json:"slug"`
	}
	if _, err := a.doJWT(ctx, http.MethodGet, a.baseURL+"/app", &out); err != nil {
		return "", err
	}
	if out.Slug == "" {
		return "", errors.New("github: /app response had an empty slug")
	}
	return out.Slug, nil
}

// TokenForOwner returns a valid installation access token for owner, minting a
// fresh one when none is cached or less than 5 minutes of lifetime remain. It
// never mints tokens for owners not requested by the caller.
func (a *AppAuth) TokenForOwner(ctx context.Context, owner string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(owner))
	if key == "" {
		return "", errors.New("github: repository owner is required for GitHub App authentication")
	}

	a.mu.Lock()
	if c, ok := a.tokens[key]; ok && c.expiresAt.Sub(a.now()) >= tokenRefreshMargin {
		a.mu.Unlock()
		return c.token, nil
	}
	om := a.ownerLocks[key]
	if om == nil {
		om = &sync.Mutex{}
		a.ownerLocks[key] = om
	}
	a.mu.Unlock()

	om.Lock()
	defer om.Unlock()

	a.mu.Lock()
	if c, ok := a.tokens[key]; ok && c.expiresAt.Sub(a.now()) >= tokenRefreshMargin {
		a.mu.Unlock()
		return c.token, nil
	}
	installID, hasInstall := a.installations[key]
	onToken := a.OnToken
	a.mu.Unlock()

	if !hasInstall {
		var err error
		installID, err = a.findInstallation(ctx, owner)
		if err != nil {
			return "", err
		}
		a.mu.Lock()
		a.installations[key] = installID
		a.mu.Unlock()
	}

	var resp struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	tokenURL := fmt.Sprintf("%s/app/installations/%d/access_tokens", a.baseURL, installID)
	if _, err := a.doJWT(ctx, http.MethodPost, tokenURL, &resp); err != nil {
		return "", err
	}
	if resp.Token == "" {
		return "", fmt.Errorf("github: installation %d for %q returned an empty access token", installID, owner)
	}
	exp, err := time.Parse(time.RFC3339, resp.ExpiresAt)
	if err != nil {
		return "", fmt.Errorf("github: parse installation token expiry for %q: %w", owner, scrub(err, resp.Token))
	}
	if onToken != nil {
		onToken(resp.Token)
	}
	a.mu.Lock()
	a.tokens[key] = cachedToken{token: resp.Token, expiresAt: exp}
	a.mu.Unlock()
	return resp.Token, nil
}

// findInstallation pages through GET /app/installations until it locates owner.
// Only the requested owner's installation ID is returned.
func (a *AppAuth) findInstallation(ctx context.Context, owner string) (int64, error) {
	type installationJSON struct {
		ID      int64 `json:"id"`
		Account struct {
			Login string `json:"login"`
		} `json:"account"`
	}
	next := a.baseURL + "/app/installations?per_page=100"
	for page := 0; next != ""; page++ {
		if page >= maxPages {
			return 0, fmt.Errorf("github: /app/installations: more than %d pages", maxPages)
		}
		var items []installationJSON
		n, err := a.doJWT(ctx, http.MethodGet, next, &items)
		if err != nil {
			return 0, err
		}
		for _, inst := range items {
			if strings.EqualFold(inst.Account.Login, owner) && inst.ID > 0 {
				return inst.ID, nil
			}
		}
		next = n
	}
	return 0, fmt.Errorf("github: app %d is not installed on %q; install the app on that account or remove it from targets", a.appID, owner)
}

// doJWT performs one JWT-authenticated request to the configured API host and
// decodes the JSON response into out. It returns the next pagination URL if any.
func (a *AppAuth) doJWT(ctx context.Context, method, rawURL string, out any) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("github: bad url: %w", err)
	}
	if u.Host != a.host || u.Scheme != a.scheme {
		return "", fmt.Errorf("github: refusing to send credentials to %s://%s, only %s://%s", u.Scheme, u.Host, a.scheme, a.host)
	}
	jwt, err := a.signJWT(a.now())
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return "", fmt.Errorf("github: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)

	resp, err := a.hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("github: %s %s: %w", method, u.Path, scrub(err, jwt))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return "", fmt.Errorf("github: read %s: %w", u.Path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", errorFor(resp, u.Path, body, jwt)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return "", fmt.Errorf("github: decode %s: %w", pathOf(rawURL), err)
		}
	}
	if m := linkNext.FindStringSubmatch(resp.Header.Get("Link")); m != nil {
		return m[1], nil
	}
	return "", nil
}

var _ TokenSource = (*AppAuth)(nil)
