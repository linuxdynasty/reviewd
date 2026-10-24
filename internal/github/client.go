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
	Number  int
	Title   string
	Draft   bool
	HeadSHA string
	BaseRef string
	Author  string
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

// Client calls the GitHub REST API with one bearer token.
type Client struct {
	baseURL string
	scheme  string
	host    string
	token   string
	hc      *http.Client
}

// New returns a client for baseURL (use DefaultBaseURL for github.com). A nil
// hc gets a client with a 30 second timeout.
func New(baseURL, token string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	baseURL = strings.TrimRight(baseURL, "/")
	host, scheme := "", ""
	if u, err := url.Parse(baseURL); err == nil {
		host, scheme = u.Host, u.Scheme
	}
	return &Client{baseURL: baseURL, scheme: scheme, host: host, token: token, hc: hc}
}

// Viewer returns the login the token authenticates as.
func (c *Client) Viewer(ctx context.Context) (string, error) {
	var out struct {
		Login string `json:"login"`
	}
	if _, err := c.get(ctx, c.baseURL+"/user", &out); err != nil {
		return "", err
	}
	return out.Login, nil
}

type repoJSON struct {
	FullName string `json:"full_name"`
	Archived bool   `json:"archived"`
	Fork     bool   `json:"fork"`
}

// ListOrgRepos lists every repository of an organization. If name is a user
// account rather than an organization, it lists that user's repositories
// instead; for a user other than the token's owner that is the public ones.
func (c *Client) ListOrgRepos(ctx context.Context, org string) ([]targets.Repo, error) {
	name := url.PathEscape(org)
	raw, err := collect[repoJSON](ctx, c, "/orgs/"+name+"/repos?per_page=100&type=all")
	var api *APIError
	if errors.As(err, &api) && api.Status == http.StatusNotFound {
		raw, err = collect[repoJSON](ctx, c, "/users/"+name+"/repos?per_page=100&type=all")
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

// ListOpenPRs lists the open pull requests of repo ("owner/name").
func (c *Client) ListOpenPRs(ctx context.Context, repo string) ([]PullRequest, error) {
	type prJSON struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Draft  bool   `json:"draft"`
		Head   struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
		User struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	raw, err := collect[prJSON](ctx, c, "/repos/"+repo+"/pulls?state=open&per_page=100")
	if err != nil {
		return nil, err
	}
	prs := make([]PullRequest, len(raw))
	for i, p := range raw {
		prs[i] = PullRequest{Number: p.Number, Title: p.Title, Draft: p.Draft,
			HeadSHA: p.Head.SHA, BaseRef: p.Base.Ref, Author: p.User.Login}
	}
	return prs, nil
}

// collect gets every page of a JSON array endpoint.
func collect[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	var all []T
	next := c.baseURL + path
	for page := 0; next != ""; page++ {
		if page >= maxPages {
			return nil, fmt.Errorf("github: %s: more than %d pages", path, maxPages)
		}
		var items []T
		n, err := c.get(ctx, next, &items)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		next = n
	}
	return all, nil
}

var linkNext = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// get performs one authenticated GET, decodes the JSON body into out, and
// returns the URL of the next page ("" when there is none).
func (c *Client) get(ctx context.Context, rawURL string, out any) (string, error) {
	body, hdr, err := c.do(ctx, http.MethodGet, rawURL, "", nil)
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

// post sends in as a JSON body to rawURL and decodes the response into out
// when out is not nil. It returns the raw response body.
func (c *Client) post(ctx context.Context, rawURL string, in, out any) ([]byte, error) {
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("github: encode request: %w", err)
	}
	body, _, err := c.do(ctx, http.MethodPost, rawURL, "", payload)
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

// do performs one authenticated request and returns the body and headers of a
// 2xx response. accept overrides the default JSON media type. The token goes
// only to the configured API host.
func (c *Client) do(ctx context.Context, method, rawURL, accept string, payload []byte) ([]byte, http.Header, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, fmt.Errorf("github: bad url: %w", err)
	}
	if u.Host != c.host || u.Scheme != c.scheme {
		return nil, nil, fmt.Errorf("github: refusing to send credentials to %s://%s, only %s://%s", u.Scheme, u.Host, c.scheme, c.host)
	}
	var reqBody io.Reader
	if payload != nil {
		reqBody = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reqBody)
	if err != nil {
		return nil, nil, fmt.Errorf("github: %w", err)
	}
	if accept == "" {
		accept = "application/vnd.github+json"
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("github: %s %s: %w", method, u.Path, scrub(err, c.token))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, nil, fmt.Errorf("github: read %s: %w", u.Path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, nil, errorFor(resp, u.Path, body, c.token)
	}
	return body, resp.Header, nil
}

// errorFor maps a non-2xx response to a RateLimitError or an APIError. The
// token is redacted from the message in case a proxy reflects the request.
func errorFor(resp *http.Response, path string, body []byte, token string) error {
	if ra := resp.Header.Get("Retry-After"); ra != "" &&
		(resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden) {
		if secs, err := strconv.Atoi(ra); err == nil {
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
