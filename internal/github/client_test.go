package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testToken = "ghp_supersecrettoken123"

func newClient(t *testing.T, h http.Handler) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(srv.URL, testToken, srv.Client())
}

func TestViewerSendsAuthAndAPIHeaders(t *testing.T) {
	var got http.Header
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		if r.URL.Path != "/user" {
			t.Errorf("path = %q, want /user", r.URL.Path)
		}
		fmt.Fprint(w, `{"login":"linuxdynasty"}`)
	}))
	login, err := c.Viewer(context.Background())
	if err != nil {
		t.Fatalf("Viewer() error = %v", err)
	}
	if login != "linuxdynasty" {
		t.Errorf("login = %q, want linuxdynasty", login)
	}
	if got.Get("Authorization") != "Bearer "+testToken {
		t.Errorf("Authorization = %q, want bearer token", got.Get("Authorization"))
	}
	if got.Get("Accept") != "application/vnd.github+json" {
		t.Errorf("Accept = %q", got.Get("Accept"))
	}
	if got.Get("X-GitHub-Api-Version") == "" || !strings.HasPrefix(got.Get("User-Agent"), "reviewd") {
		t.Errorf("missing API version or user agent: %v", got)
	}
}

func TestListOrgReposFollowsPaginationAndMapsFlags(t *testing.T) {
	var srvURL string
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("page") {
		case "":
			w.Header().Set("Link", fmt.Sprintf(`<%s/orgs/eshu-hq/repos?per_page=100&page=2>; rel="next"`, srvURL))
			fmt.Fprint(w, `[{"full_name":"eshu-hq/eshu","archived":false,"fork":false},{"full_name":"eshu-hq/old","archived":true,"fork":false}]`)
		case "2":
			fmt.Fprint(w, `[{"full_name":"eshu-hq/forked","archived":false,"fork":true}]`)
		default:
			t.Errorf("unexpected page %q", r.URL.Query().Get("page"))
		}
	}))
	srvURL = c.baseURL

	repos, err := c.ListOrgRepos(context.Background(), "eshu-hq")
	if err != nil {
		t.Fatalf("ListOrgRepos() error = %v", err)
	}
	if len(repos) != 3 {
		t.Fatalf("len = %d, want 3 across two pages: %+v", len(repos), repos)
	}
	if !repos[1].Archived || repos[0].Archived {
		t.Errorf("archived flag not mapped: %+v", repos)
	}
	if !repos[2].Fork {
		t.Errorf("fork flag not mapped: %+v", repos)
	}
}

func TestListOrgReposFallsBackToUserAccount(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/orgs/linuxdynasty/repos":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)
		case "/users/linuxdynasty/repos":
			fmt.Fprint(w, `[{"full_name":"linuxdynasty/fleetboard"}]`)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	}))
	repos, err := c.ListOrgRepos(context.Background(), "linuxdynasty")
	if err != nil {
		t.Fatalf("ListOrgRepos() error = %v", err)
	}
	if len(repos) != 1 || repos[0].FullName != "linuxdynasty/fleetboard" {
		t.Errorf("repos = %+v, want the user's repo", repos)
	}
}

func TestPaginationNeverSendsTheTokenToAnotherHost(t *testing.T) {
	evilHit := false
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHit = true
		if r.Header.Get("Authorization") != "" {
			t.Errorf("token leaked to foreign host")
		}
		fmt.Fprint(w, `[]`)
	}))
	defer evil.Close()

	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", fmt.Sprintf(`<%s/steal>; rel="next"`, evil.URL))
		fmt.Fprint(w, `[{"full_name":"a/b"}]`)
	}))
	_, err := c.ListOrgRepos(context.Background(), "a")
	if err == nil {
		t.Fatal("ListOrgRepos() succeeded, want an error for a cross-host next link")
	}
	if evilHit {
		t.Error("client contacted the foreign host")
	}
}

func TestListOpenPRsMapsFields(t *testing.T) {
	wantUpdated := time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC)
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/eshu-hq/eshu/pulls" || r.URL.Query().Get("state") != "open" {
			t.Errorf("request = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		fmt.Fprint(w, `[{"number":8916,"title":"feat: x","draft":false,"updated_at":"2026-12-21T13:00:00Z","head":{"sha":"abc123"},"base":{"ref":"main","sha":"base111","repo":{"default_branch":"main"}},"user":{"login":"someone"}},
		                 {"number":8917,"title":"wip","draft":true,"head":{"sha":"def456"},"base":{"ref":"release","sha":"base222","repo":{"default_branch":"main"}},"user":{"login":"other"}}]`)
	}))
	prs, err := c.ListOpenPRs(context.Background(), "eshu-hq/eshu")
	if err != nil {
		t.Fatalf("ListOpenPRs() error = %v", err)
	}
	if len(prs) != 2 {
		t.Fatalf("len = %d, want 2", len(prs))
	}
	want := PullRequest{Number: 8916, Title: "feat: x", HeadSHA: "abc123", BaseRef: "main", BaseSHA: "base111", DefaultBranch: "main", Author: "someone", UpdatedAt: wantUpdated}
	if prs[0] != want {
		t.Errorf("prs[0] = %+v, want %+v", prs[0], want)
	}
	if !prs[1].Draft || prs[1].BaseSHA != "base222" || prs[1].DefaultBranch != "main" {
		t.Errorf("prs[1] = %+v, want draft with BaseSHA and DefaultBranch", prs[1])
	}
}

func TestRateLimitIsATypedError(t *testing.T) {
	reset := time.Now().Add(90 * time.Second).Unix()
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", fmt.Sprint(reset))
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"message":"API rate limit exceeded"}`)
	}))
	_, err := c.ListOpenPRs(context.Background(), "a/b")
	var rl *RateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("error = %v, want *RateLimitError", err)
	}
	if rl.RetryAfter < 60*time.Second || rl.RetryAfter > 100*time.Second {
		t.Errorf("RetryAfter = %v, want about 90s from the reset header", rl.RetryAfter)
	}
}

func TestRetryAfterHeaderWinsOn429(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	_, err := c.Viewer(context.Background())
	var rl *RateLimitError
	if !errors.As(err, &rl) || rl.RetryAfter != 30*time.Second {
		t.Fatalf("error = %v, want RateLimitError with RetryAfter 30s", err)
	}
}

func TestRetryAfterNonPositiveClampedToOneSecond(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		header string
	}{
		{name: "429 zero", status: http.StatusTooManyRequests, header: "0"},
		{name: "403 zero", status: http.StatusForbidden, header: "0"},
		{name: "429 negative", status: http.StatusTooManyRequests, header: "-5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", tc.header)
				w.WriteHeader(tc.status)
			}))
			_, err := c.Viewer(context.Background())
			var rl *RateLimitError
			if !errors.As(err, &rl) {
				t.Fatalf("error = %v, want *RateLimitError", err)
			}
			if rl.RetryAfter != time.Second {
				t.Errorf("RetryAfter = %v, want 1s", rl.RetryAfter)
			}
		})
	}
}

func TestAPIErrorsNeverContainTheToken(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"message":"Bad credentials"}`)
	}))
	_, err := c.Viewer(context.Background())
	var api *APIError
	if !errors.As(err, &api) || api.Status != http.StatusUnauthorized {
		t.Fatalf("error = %v, want *APIError with status 401", err)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("error text leaks the token: %q", err)
	}
	if !strings.Contains(err.Error(), "Bad credentials") {
		t.Errorf("error = %q, want the API message", err)
	}
}

func TestNonJSONErrorBodyIsRedacted(t *testing.T) {
	// A proxy that reflects the Authorization header into an HTML error page
	// must not get the token into reviewd's logs.
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprintf(w, "<html>upstream said: %s</html>", r.Header.Get("Authorization"))
	}))
	_, err := c.Viewer(context.Background())
	if err == nil {
		t.Fatal("Viewer() succeeded, want an error")
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("error text leaks the token: %q", err)
	}
	if !strings.Contains(err.Error(), "502") {
		t.Errorf("error = %q, want the status code", err)
	}
}

func TestContextCancellationStopsRequest(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Viewer(ctx); err == nil {
		t.Fatal("Viewer() succeeded, want a context error")
	}
}

func TestTheTokenIsNeverSentOverADifferentSchemeThanTheBaseURL(t *testing.T) {
	c := New("https://api.example.test", testToken, nil)
	for _, u := range []string{"http://api.example.test/repos", "ftp://api.example.test/x"} {
		if _, err := c.get(context.Background(), u, new(any)); err == nil || !strings.Contains(err.Error(), "refusing") {
			t.Errorf("get(%q) error = %v, want a refusal before any request", u, err)
		}
	}
}
