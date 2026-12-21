package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestGetPullMapsReviewFields(t *testing.T) {
	wantUpdated := time.Date(2026, 12, 21, 12, 34, 56, 0, time.UTC)
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/pulls/7" {
			t.Errorf("path = %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"number":7,"title":"feat: x","body":"Claims byte-identical output.","draft":false,"state":"closed","merged":true,
			"changed_files":3,"additions":40,"deletions":5,"updated_at":"2026-12-21T12:34:56Z",
			"head":{"sha":"headsha","ref":"feature","repo":{"id":9,"full_name":"O/R"}},"base":{"sha":"basesha","ref":"main","repo":{"id":9,"full_name":"o/r","default_branch":"main"}},
			"user":{"login":"someone"}}`)
	}))
	got, err := c.GetPull(context.Background(), "o/r", 7)
	if err != nil {
		t.Fatalf("GetPull() error = %v", err)
	}
	want := PullDetail{
		PullRequest:  PullRequest{Number: 7, Title: "feat: x", HeadSHA: "headsha", BaseRef: "main", BaseSHA: "basesha", DefaultBranch: "main", Author: "someone", UpdatedAt: wantUpdated},
		Body:         "Claims byte-identical output.",
		ChangedFiles: 3, Additions: 40, Deletions: 5,
		State: "closed", Merged: true,
	}
	if got != want {
		t.Errorf("GetPull() = %+v, want %+v", got, want)
	}
}

func TestGetDiffAsksForDiffMediaType(t *testing.T) {
	var accept string
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accept = r.Header.Get("Accept")
		fmt.Fprint(w, "diff --git a/x b/x\n+added\n")
	}))
	diff, err := c.GetDiff(context.Background(), "o/r", 7)
	if err != nil {
		t.Fatalf("GetDiff() error = %v", err)
	}
	if accept != "application/vnd.github.diff" {
		t.Errorf("Accept = %q, want the diff media type", accept)
	}
	if !strings.Contains(diff, "+added") {
		t.Errorf("diff = %q, want the raw body", diff)
	}
}

func TestListFilesPaginatesAndKeepsPatch(t *testing.T) {
	var base string
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			fmt.Fprint(w, `[{"filename":"b.go","status":"removed","additions":0,"deletions":9}]`)
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/pulls/7/files?per_page=100&page=2>; rel="next"`, base))
		fmt.Fprint(w, `[{"filename":"a.go","status":"modified","additions":2,"deletions":1,"patch":"@@ -1 +1,2 @@"}]`)
	}))
	base = c.baseURL
	files, err := c.ListFiles(context.Background(), "o/r", 7)
	if err != nil {
		t.Fatalf("ListFiles() error = %v", err)
	}
	if len(files) != 2 || files[0].Patch == "" || files[1].Status != "removed" || files[1].Patch != "" {
		t.Errorf("files = %+v, want two files across pages, patch only on the first", files)
	}
}

func TestListFilesKeepsTheNameARenamedFileHad(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"filename":"moved/x.go","previous_filename":"core/x.go","status":"renamed"}]`)
	}))
	files, err := c.ListFiles(context.Background(), "o/r", 7)
	if err != nil {
		t.Fatalf("ListFiles() error = %v", err)
	}
	if len(files) != 1 || files[0].Filename != "moved/x.go" || files[0].PreviousFilename != "core/x.go" {
		t.Errorf("files = %+v, want the new name and the previous one", files)
	}
}

func TestListCheckRunsReadsWrappedList(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/commits/abc/check-runs" {
			t.Errorf("path = %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"total_count":2,"check_runs":[
			{"name":"lint","status":"completed","conclusion":"success"},
			{"name":"test","status":"in_progress","conclusion":null}]}`)
	}))
	runs, err := c.ListCheckRuns(context.Background(), "o/r", "abc")
	if err != nil {
		t.Fatalf("ListCheckRuns() error = %v", err)
	}
	if len(runs) != 2 || runs[0].Conclusion != "success" || runs[1].Conclusion != "" || runs[1].Status != "in_progress" {
		t.Errorf("runs = %+v, want lint success and test still running with no conclusion", runs)
	}
}

func TestListReviewsAndCommentsMapPriorFeedback(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/pulls/7/reviews":
			fmt.Fprint(w, `[{"id":11,"state":"COMMENTED","body":"first pass","commit_id":"old","user":{"login":"linuxdynasty"}}]`)
		case "/repos/o/r/pulls/7/comments":
			fmt.Fprint(w, `[{"id":21,"path":"a.go","line":10,"body":"P1: bad","commit_id":"old","in_reply_to_id":0,"user":{"login":"linuxdynasty"}},
				{"id":22,"path":"a.go","line":10,"body":"fixed","commit_id":"new","in_reply_to_id":21,"user":{"login":"author"}}]`)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	}))
	reviews, err := c.ListReviews(context.Background(), "o/r", 7)
	if err != nil || len(reviews) != 1 || reviews[0].ID != 11 || reviews[0].Author != "linuxdynasty" || reviews[0].CommitSHA != "old" {
		t.Fatalf("ListReviews() = %+v, %v", reviews, err)
	}
	comments, err := c.ListReviewComments(context.Background(), "o/r", 7)
	if err != nil || len(comments) != 2 {
		t.Fatalf("ListReviewComments() = %+v, %v", comments, err)
	}
	if comments[1].InReplyTo != 21 || comments[0].Line != 10 || comments[0].Path != "a.go" {
		t.Errorf("comments = %+v, want path, line and reply linkage", comments)
	}
}

func TestCreateReviewIsAlwaysACommentReview(t *testing.T) {
	var body map[string]any
	var method, contentType string
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, contentType = r.Method, r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("request body is not JSON: %v", err)
		}
		if r.URL.Path != "/repos/o/r/pulls/7/reviews" {
			t.Errorf("path = %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"id":99}`)
	}))
	id, err := c.CreateReview(context.Background(), "o/r", 7, ReviewRequest{
		CommitSHA: "headsha",
		Body:      "verdict",
		Comments:  []ReviewComment{{Path: "a.go", Line: 10, Body: "P1: bad"}},
	})
	if err != nil {
		t.Fatalf("CreateReview() error = %v", err)
	}
	if id != 99 {
		t.Errorf("id = %d, want 99", id)
	}
	if method != http.MethodPost || contentType != "application/json" {
		t.Errorf("method = %s, content-type = %q", method, contentType)
	}
	if body["event"] != "COMMENT" {
		t.Errorf("event = %v, want COMMENT: reviewd must never approve or request changes", body["event"])
	}
	if body["commit_id"] != "headsha" || body["body"] != "verdict" {
		t.Errorf("body = %v, want commit_id and body carried", body)
	}
	cs, _ := body["comments"].([]any)
	if len(cs) != 1 {
		t.Fatalf("comments = %v, want 1", body["comments"])
	}
	c0, _ := cs[0].(map[string]any)
	if c0["path"] != "a.go" || c0["line"] != float64(10) || c0["side"] != "RIGHT" || c0["body"] != "P1: bad" {
		t.Errorf("inline comment = %v, want path, line, side RIGHT and body", c0)
	}
}

func TestCreateReviewSurfacesRejectedInlineLine(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		fmt.Fprint(w, `{"message":"Unprocessable Entity","errors":["Line could not be resolved"]}`)
	}))
	_, err := c.CreateReview(context.Background(), "o/r", 7, ReviewRequest{CommitSHA: "h", Body: "b"})
	var api *APIError
	if !errors.As(err, &api) || api.Status != http.StatusUnprocessableEntity {
		t.Fatalf("error = %v, want *APIError 422 so the poster can drop the bad inline comment", err)
	}
}

func TestAddReactionPostsThumbsUpOnTheIssue(t *testing.T) {
	var body map[string]any
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/o/r/issues/7/reactions" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":1,"content":"+1"}`)
	}))
	if err := c.AddThumbsUp(context.Background(), "o/r", 7); err != nil {
		t.Fatalf("AddThumbsUp() error = %v", err)
	}
	if body["content"] != "+1" {
		t.Errorf("content = %v, want +1", body["content"])
	}
}

func TestPostNeverSendsTheTokenToAnotherHost(t *testing.T) {
	c := New("https://api.example.test", testToken, nil)
	if _, err := c.post(context.Background(), "https://evil.example.test/steal", map[string]string{}, nil); err == nil {
		t.Fatal("post() to a foreign host succeeded, want a refusal")
	}
}

func TestDefaultBranchReadsTheRepository(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r" {
			t.Errorf("path = %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"full_name":"o/r","default_branch":"trunk"}`)
	}))
	got, err := c.DefaultBranch(context.Background(), "o/r")
	if err != nil || got != "trunk" {
		t.Errorf("DefaultBranch() = %q, %v, want trunk", got, err)
	}
}

func TestGetPullSaysWhetherTheBranchIsInAnotherRepository(t *testing.T) {
	for name, tc := range map[string]struct {
		head     string
		wantFork bool
	}{
		"same repository":                {`{"sha":"h","repo":{"id":9,"full_name":"o/r"}}`, false},
		"same repository, renamed":       {`{"sha":"h","repo":{"id":9,"full_name":"o/renamed"}}`, false},
		"a fork":                         {`{"sha":"h","repo":{"id":10,"full_name":"stranger/r"}}`, true},
		"a fork with the same full name": {`{"sha":"h","repo":{"id":10,"full_name":"o/r"}}`, true},
		"a deleted fork (null repo)":     {`{"sha":"h","repo":null}`, true},
		"no repo field at all":           {`{"sha":"h"}`, true},
		"a repo with no id":              {`{"sha":"h","repo":{"full_name":"o/r"}}`, true},
		"a repo with a zero id":          {`{"sha":"h","repo":{"id":0,"full_name":"o/r"}}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `{"number":7,"title":"t","state":"open","head":`+tc.head+`,"base":{"sha":"b","ref":"main","repo":{"id":9,"full_name":"o/r"}},"user":{"login":"u"}}`)
			}))
			got, err := c.GetPull(context.Background(), "o/r", 7)
			if err != nil {
				t.Fatal(err)
			}
			if got.FromFork != tc.wantFork {
				t.Errorf("FromFork = %v, want %v: only the same repository id is the same repository, and an unknown source counts as a fork", got.FromFork, tc.wantFork)
			}
		})
	}
}

func TestGetPullWithAnEmptyBaseRepositoryIsAFork(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"number":7,"title":"t","state":"open","head":{"sha":"h","repo":{}},"base":{"sha":"b","ref":"main","repo":{}},"user":{"login":"u"}}`)
	}))
	got, err := c.GetPull(context.Background(), "o/r", 7)
	if err != nil {
		t.Fatal(err)
	}
	if !got.FromFork {
		t.Error("two empty repositories compared equal, so a pull request of unknown origin would have its code run")
	}
}
