package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestListOpenPRsAndGetPullMapAuthorAssociation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/pulls":
			fmt.Fprint(w, `[{"number":9,"title":"t","draft":false,"author_association":"FIRST_TIME_CONTRIBUTOR","head":{"sha":"abc"},"base":{"ref":"main"},"user":{"login":"ext"}}]`)
		case "/repos/o/r/pulls/9":
			fmt.Fprint(w, `{"number":9,"title":"t","body":"b","state":"open","author_association":"COLLABORATOR","head":{"sha":"abc","repo":{"id":1}},"base":{"sha":"def","ref":"main","repo":{"id":1}},"user":{"login":"col"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "tok", srv.Client())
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
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/issues/12/comments" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("page") == "2" {
			fmt.Fprint(w, `[{"id":20,"body":"/reviewd","author_association":"OWNER","created_at":"2026-11-29T12:05:00Z","user":{"login":"maint"}}]`)
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/issues/12/comments?page=2>; rel="next"`, srvURL))
		fmt.Fprint(w, `[{"id":10,"body":"looks interesting","author_association":"NONE","created_at":"2026-11-29T12:00:00Z","user":{"login":"ext"}}]`)
	}))
	defer srv.Close()
	srvURL = srv.URL

	c := New(srv.URL, "tok", srv.Client())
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
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/repos/o/r/actions/runs" ||
					r.URL.Query().Get("head_sha") != "deadbeef" ||
					r.URL.Query().Get("status") != "action_required" {
					t.Errorf("unexpected query: %s", r.URL.String())
					http.NotFound(w, r)
					return
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			c := New(srv.URL, "tok", srv.Client())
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
