package github

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateCommitStatusPostsPayloadAndTruncatesDescription(t *testing.T) {
	var gotPath, gotMethod string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":1}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "tok", srv.Client())
	longDesc := strings.Repeat("x", 200)
	err := c.CreateCommitStatus(context.Background(), "o/r", "abc1234", CommitStatus{
		State:       "pending",
		Context:     "reviewd",
		Description: longDesc,
		TargetURL:   "https://github.com/o/r/pull/7#pullrequestreview-99",
	})
	if err != nil {
		t.Fatalf("CreateCommitStatus() error = %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/repos/o/r/statuses/abc1234" {
		t.Fatalf("request = %s %s, want POST /repos/o/r/statuses/abc1234", gotMethod, gotPath)
	}
	if gotBody["state"] != "pending" || gotBody["context"] != "reviewd" {
		t.Errorf("body = %v, want state=pending context=reviewd", gotBody)
	}
	if gotBody["target_url"] != "https://github.com/o/r/pull/7#pullrequestreview-99" {
		t.Errorf("target_url = %q", gotBody["target_url"])
	}
	if len(gotBody["description"]) != 140 {
		t.Errorf("len(description) = %d, want 140 (GitHub limit)", len(gotBody["description"]))
	}
}
