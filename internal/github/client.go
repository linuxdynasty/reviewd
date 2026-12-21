// Package github is a small GitHub REST client for the calls reviewd makes.
//
// It talks to the API directly instead of shelling out to the gh CLI, so the
// reviewd binary has no runtime dependency on gh and never mutates gh's global
// auth state. The token is sent only to the configured API host: pagination
// links that point elsewhere are refused, and the token never appears in an
// error message.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/linuxdynasty/reviewd/internal/targets"
)

// DefaultBaseURL is the public GitHub API.
const DefaultBaseURL = "https://api.github.com"

const (
	apiVersion   = "2022-11-28"
	userAgent    = "reviewd"
	maxPages     = 200
	maxBodyBytes = 32 << 20
)

// PullRequest is the subset of a pull request that the poller needs.
type PullRequest struct {
	Number            int
	Title             string
	Draft             bool
	HeadSHA           string
	BaseRef           string
	BaseSHA           string
	DefaultBranch     string
	Author            string
	AuthorAssociation string
	UpdatedAt         time.Time
}

// RateLimitError means GitHub asked the client to slow down.
type RateLimitError struct {
	// RetryAfter is how long to wait before the next request.
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("github: rate limited, retry in %s", e.RetryAfter.Round(time.Second))
}

// APIError is a non-success response that is not a rate limit.
type APIError struct {
	Status  int
	Path    string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("github: %s: %d %s", e.Path, e.Status, e.Message)
}

// Client calls the GitHub REST API with credentials from a TokenSource.
type Client struct {
	baseURL string
	scheme  string
	host    string
	tokens  TokenSource
	hc      *http.Client
	openPRs prETagCache
}

// New returns a client for baseURL (use DefaultBaseURL for github.com) using a
// static bearer token. A nil hc gets a client with a 30 second timeout.
func New(baseURL, token string, hc *http.Client) *Client {
	return NewWithTokenSource(baseURL, staticTokenSource(token), hc)
}

// NewWithTokenSource returns a client for baseURL that asks tokens for a bearer
// token scoped to the repository or organization owner on each call. A nil hc
// gets a client with a 30 second timeout.
func NewWithTokenSource(baseURL string, tokens TokenSource, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	if tokens == nil {
		tokens = staticTokenSource("")
	}
	baseURL = strings.TrimRight(baseURL, "/")
	host, scheme := "", ""
	if u, err := url.Parse(baseURL); err == nil {
		host, scheme = u.Host, u.Scheme
	}
	return &Client{baseURL: baseURL, scheme: scheme, host: host, tokens: tokens, hc: hc}
}

func ownerOf(repo string) string {
	owner, _, _ := strings.Cut(repo, "/")
	return owner
}

// Viewer returns the login the token authenticates as.
func (c *Client) Viewer(ctx context.Context) (string, error) {
	var out struct {
		Login string `json:"login"`
	}
	if _, err := c.getFor(ctx, "", c.baseURL+"/user", &out); err != nil {
		return "", err
	}
	return out.Login, nil
}

type repoJSON struct {
	FullName string `json:"full_name"`
	Archived bool   `json:"archived"`
	Fork     bool   `json:"fork"`
}

// ListOrgRepos lists every repository of an organization. With a GitHub App
// installation token it reads /installation/repositories (which includes
// private repositories for both organization and personal-account
// installations). With a personal access token, if name is a user account
// rather than an organization, it lists that user's repositories instead.
func (c *Client) ListOrgRepos(ctx context.Context, org string) ([]targets.Repo, error) {
	if _, isStatic := c.tokens.(staticTokenSource); !isStatic {
		repos, err := c.listInstallationRepos(ctx, org)
		if err == nil {
			return repos, nil
		}
		var api *APIError
		if !errors.As(err, &api) || api.Status != http.StatusNotFound {
			return nil, err
		}
	}
	name := url.PathEscape(org)
	raw, err := collectFor[repoJSON](ctx, c, org, "/orgs/"+name+"/repos?per_page=100&type=all")
	var api *APIError
	if errors.As(err, &api) && api.Status == http.StatusNotFound {
		raw, err = collectFor[repoJSON](ctx, c, org, "/users/"+name+"/repos?per_page=100&type=all")
	}
	if err != nil {
		return nil, err
	}
	repos := make([]targets.Repo, len(raw))
	for i, r := range raw {
		repos[i] = targets.Repo{FullName: r.FullName, Archived: r.Archived, Fork: r.Fork}
	}
	return repos, nil
}

// listInstallationRepos lists the repositories accessible to the GitHub App
// installation for owner, filtered to repositories owned by owner.
func (c *Client) listInstallationRepos(ctx context.Context, owner string) ([]targets.Repo, error) {
	var repos []targets.Repo
	next := c.baseURL + "/installation/repositories?per_page=100"
	for page := 0; next != ""; page++ {
		if page >= maxPages {
			return nil, fmt.Errorf("github: /installation/repositories: more than %d pages", maxPages)
		}
		var wrapper struct {
			Repositories []repoJSON `json:"repositories"`
		}
		n, err := c.getFor(ctx, owner, next, &wrapper)
		if err != nil {
			return nil, err
		}
		for _, r := range wrapper.Repositories {
			if strings.EqualFold(ownerOf(r.FullName), owner) {
				repos = append(repos, targets.Repo{FullName: r.FullName, Archived: r.Archived, Fork: r.Fork})
			}
		}
		next = n
	}
	return repos, nil
}

type openPRJSON struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Draft  bool   `json:"draft"`
	Head   struct {
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo *struct {
			DefaultBranch string `json:"default_branch"`
		} `json:"repo"`
	} `json:"base"`
	User struct {
		Login string `json:"login"`
	} `json:"user"`
	AuthorAssociation string    `json:"author_association"`
	UpdatedAt         time.Time `json:"updated_at"`
}

func mapOpenPRs(raw []openPRJSON) []PullRequest {
	prs := make([]PullRequest, len(raw))
	for i, p := range raw {
		defaultBranch := ""
		if p.Base.Repo != nil {
			defaultBranch = p.Base.Repo.DefaultBranch
		}
		prs[i] = PullRequest{
			Number: p.Number, Title: p.Title, Draft: p.Draft,
			HeadSHA: p.Head.SHA, BaseRef: p.Base.Ref, BaseSHA: p.Base.SHA,
			DefaultBranch: defaultBranch, Author: p.User.Login,
			AuthorAssociation: p.AuthorAssociation, UpdatedAt: p.UpdatedAt,
		}
	}
	return prs
}

// ListOpenPRs lists the open pull requests of repo ("owner/name"). Single-page
// responses carrying an ETag are cached per client so subsequent polls send
// If-None-Match and reuse the cached list on HTTP 304 Not Modified.
func (c *Client) ListOpenPRs(ctx context.Context, repo string) ([]PullRequest, error) {
	path := "/repos/" + repo + "/pulls?state=open&per_page=100"
	firstURL := c.baseURL + path
	owner := ownerOf(repo)
	etag, cached, hasCache := c.openPRs.get(c.baseURL, repo)

	status, body, hdr, err := c.doRequest(ctx, owner, http.MethodGet, firstURL, "", etag, nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotModified && hasCache {
		return cached, nil
	}
	var all []openPRJSON
	if err := json.Unmarshal(body, &all); err != nil {
		return nil, fmt.Errorf("github: decode %s: %w", pathOf(firstURL), err)
	}
	next := ""
	if m := linkNext.FindStringSubmatch(hdr.Get("Link")); m != nil {
		next = m[1]
	}
	if next == "" {
		prs := mapOpenPRs(all)
		if respETag := strings.TrimSpace(hdr.Get("ETag")); respETag != "" {
			c.openPRs.set(c.baseURL, repo, respETag, prs)
		} else {
			c.openPRs.delete(c.baseURL, repo)
		}
		return prs, nil
	}
	c.openPRs.delete(c.baseURL, repo)
	for page := 1; next != ""; page++ {
		if page >= maxPages {
			return nil, fmt.Errorf("github: %s: more than %d pages", path, maxPages)
		}
		var items []openPRJSON
		n, err := c.getFor(ctx, owner, next, &items)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		next = n
	}
	return mapOpenPRs(all), nil
}

// collectFor gets every page of a JSON array endpoint authenticated for owner.
func collectFor[T any](ctx context.Context, c *Client, owner, path string) ([]T, error) {
	var all []T
	next := c.baseURL + path
	for page := 0; next != ""; page++ {
		if page >= maxPages {
			return nil, fmt.Errorf("github: %s: more than %d pages", path, maxPages)
		}
		var items []T
		n, err := c.getFor(ctx, owner, next, &items)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		next = n
	}
	return all, nil
}

var linkNext = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// get performs one authenticated GET with no owner scope (for static tokens).
func (c *Client) get(ctx context.Context, rawURL string, out any) (string, error) {
	return c.getFor(ctx, "", rawURL, out)
}

// getFor performs one authenticated GET for owner, decodes the JSON body into
// out, and returns the URL of the next page ("" when there is none).
func (c *Client) getFor(ctx context.Context, owner, rawURL string, out any) (string, error) {
	body, hdr, err := c.do(ctx, owner, http.MethodGet, rawURL, "", nil)
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return "", fmt.Errorf("github: decode %s: %w", pathOf(rawURL), err)
	}
	if m := linkNext.FindStringSubmatch(hdr.Get("Link")); m != nil {
		return m[1], nil
	}
	return "", nil
}

// post sends in as a JSON body with no owner scope (for static tokens).
func (c *Client) post(ctx context.Context, rawURL string, in, out any) ([]byte, error) {
	return c.postFor(ctx, "", rawURL, in, out)
}

// postFor sends in as a JSON body to rawURL authenticated for owner and decodes
// the response into out when out is not nil. It returns the raw response body.
func (c *Client) postFor(ctx context.Context, owner, rawURL string, in, out any) ([]byte, error) {
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("github: encode request: %w", err)
	}
	body, _, err := c.do(ctx, owner, http.MethodPost, rawURL, "", payload)
	if err != nil {
		return nil, err
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return nil, fmt.Errorf("github: decode %s: %w", pathOf(rawURL), err)
		}
	}
	return body, nil
}

func pathOf(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil {
		return u.Path
	}
	return rawURL
}

// do performs one authenticated request for owner and returns the body and
// headers of a 2xx response. accept overrides the default JSON media type. The
// token goes only to the configured API host.
func (c *Client) do(ctx context.Context, owner, method, rawURL, accept string, payload []byte) ([]byte, http.Header, error) {
	_, body, hdr, err := c.doRequest(ctx, owner, method, rawURL, accept, "", payload)
	return body, hdr, err
}

// doRequest performs one authenticated request for owner. When ifNoneMatch is
// non-empty, an HTTP 304 Not Modified response is returned cleanly with a nil
// body instead of an APIError.
func (c *Client) doRequest(ctx context.Context, owner, method, rawURL, accept, ifNoneMatch string, payload []byte) (int, []byte, http.Header, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("github: bad url: %w", err)
	}
	if u.Host != c.host || u.Scheme != c.scheme {
		return 0, nil, nil, fmt.Errorf("github: refusing to send credentials to %s://%s, only %s://%s", u.Scheme, u.Host, c.scheme, c.host)
	}
	token, err := c.tokens.TokenForOwner(ctx, owner)
	if err != nil {
		return 0, nil, nil, err
	}
	var reqBody io.Reader
	if payload != nil {
		reqBody = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reqBody)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("github: %w", err)
	}
	if accept == "" {
		accept = "application/vnd.github+json"
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	if ifNoneMatch != "" {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("github: %s %s: %w", method, u.Path, scrub(err, token))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("github: read %s: %w", u.Path, err)
	}
	if resp.StatusCode == http.StatusNotModified && ifNoneMatch != "" {
		return resp.StatusCode, nil, resp.Header, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, nil, nil, errorFor(resp, u.Path, body, token)
	}
	return resp.StatusCode, body, resp.Header, nil
}

// errorFor maps a non-2xx response to a RateLimitError or an APIError. The
// token is redacted from the message in case a proxy reflects the request.
func errorFor(resp *http.Response, path string, body []byte, token string) error {
	if ra := resp.Header.Get("Retry-After"); ra != "" &&
		(resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden) {
		if secs, err := strconv.Atoi(ra); err == nil {
			if secs < 1 {
				secs = 1
			}
			return &RateLimitError{RetryAfter: time.Duration(secs) * time.Second}
		}
	}
	limited := resp.StatusCode == http.StatusTooManyRequests ||
		(resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0")
	if limited {
		wait := time.Minute
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			wait = time.Until(time.Unix(reset, 0))
			if wait < time.Second {
				wait = time.Second
			}
		}
		return &RateLimitError{RetryAfter: wait}
	}
	msg := strings.TrimSpace(string(body))
	var parsed struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Message != "" {
		msg = parsed.Message
	}
	if token != "" {
		msg = strings.ReplaceAll(msg, token, "[redacted]")
	}
	if len(msg) > 200 {
		msg = msg[:200] + "..."
	}
	return &APIError{Status: resp.StatusCode, Path: path, Message: msg}
}

// scrub removes the token from a transport error, defensively.
func scrub(err error, token string) error {
	if token == "" || !strings.Contains(err.Error(), token) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), token, "[redacted]"))
}
