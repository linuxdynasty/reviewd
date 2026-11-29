package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fakeResponse(status int, body string, headers map[string]string) *http.Response {
	h := make(http.Header)
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestListOpenPRsAndGetPullMapAuthorAssociation(t *testing.T) {
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/repos/o/r/pulls":
			return fakeResponse(200, `[{"number":9,"title":"t","draft":false,"author_association":"FIRST_TIME_CONTRIBUTOR","head":{"sha":"abc"},"base":{"ref":"main"},"user":{"login":"ext"}}]`, nil), nil
		case "/repos/o/r/pulls/9":
			return fakeResponse(200, `{"number":9,"title":"t","body":"b","state":"open","author_association":"COLLABORATOR","head":{"sha":"abc","repo":{"id":1}},"base":{"sha":"def","ref":"main","repo":{"id":1}},"user":{"login":"col"}}`, nil), nil
		default:
			return fakeResponse(404, `{"message":"not found"}`, nil), nil
		}
	})}

	c := New("https://api.example.test", "tok", hc)
	prs, err := c.ListOpenPRs(context.Background(), "o/r")
	if err != nil || len(prs) != 1 || prs[0].AuthorAssociation != "FIRST_TIME_CONTRIBUTOR" {
		t.Fatalf("ListOpenPRs() = %+v, %v; want AuthorAssociation=FIRST_TIME_CONTRIBUTOR", prs, err)
	}
	det, err := c.GetPull(context.Background(), "o/r", 9)
	if err != nil || det.AuthorAssociation != "COLLABORATOR" {
		t.Fatalf("GetPull() = %+v, %v; want AuthorAssociation=COLLABORATOR", det, err)
	}
}

func TestListIssueCommentsPaginatesAndMapsFields(t *testing.T) {
	const base = "https://api.example.test"
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/repos/o/r/issues/12/comments" {
			return fakeResponse(404, `{"message":"not found"}`, nil), nil
		}
		if r.URL.Query().Get("page") == "2" {
			return fakeResponse(200, `[{"id":20,"body":"/reviewd","author_association":"OWNER","created_at":"2026-11-29T12:05:00Z","user":{"login":"maint"}}]`, nil), nil
		}
		return fakeResponse(200,
			`[{"id":10,"body":"looks interesting","author_association":"NONE","created_at":"2026-11-29T12:00:00Z","user":{"login":"ext"}}]`,
			map[string]string{"Link": `<` + base + `/repos/o/r/issues/12/comments?page=2>; rel="next"`},
		), nil
	})}

	c := New(base, "tok", hc)
	got, err := c.ListIssueComments(context.Background(), "o/r", 12)
	if err != nil {
		t.Fatalf("ListIssueComments() error = %v", err)
	}
	if len(got) != 2 || got[0].ID != 10 || got[1].ID != 20 || got[1].Author != "maint" || got[1].AuthorAssociation != "OWNER" || got[1].Body != "/reviewd" {
		t.Fatalf("comments = %+v, want 2 mapped comments across pages", got)
	}
}

func TestHasActionRequiredWorkflows(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		want     bool
		wantCode int
	}{
		{"action required present", 200, `{"total_count":1,"workflow_runs":[{"id":99,"status":"action_required"}]}`, true, 0},
		{"none waiting", 200, `{"total_count":0,"workflow_runs":[]}`, false, 0},
		{"forbidden surfaces APIError", 403, `{"message":"Resource not accessible by integration"}`, false, 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/repos/o/r/actions/runs" ||
					r.URL.Query().Get("head_sha") != "deadbeef" ||
					r.URL.Query().Get("status") != "action_required" ||
					r.URL.Query().Get("per_page") != "1" {
					t.Errorf("unexpected query: %s", r.URL.String())
					return fakeResponse(404, `{"message":"not found"}`, nil), nil
				}
				return fakeResponse(tc.status, tc.body, nil), nil
			})}
			c := New("https://api.example.test", "tok", hc)
			got, err := c.HasActionRequiredWorkflows(context.Background(), "o/r", "deadbeef")
			if tc.wantCode != 0 {
				var api *APIError
				if !errors.As(err, &api) || api.Status != tc.wantCode {
					t.Fatalf("err = %v, want *APIError status %d", err, tc.wantCode)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("HasActionRequiredWorkflows() = %v, %v; want %v, nil", got, err, tc.want)
			}
		})
	}
}
