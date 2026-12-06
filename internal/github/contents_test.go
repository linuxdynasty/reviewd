package github

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestReadRepoFileDecodesBase64AndEscapesPathAndRef(t *testing.T) {
	wantBody := "[[proof_rules]]\nid = \"ui\"\n"
	encoded := base64.StdEncoding.EncodeToString([]byte(wantBody))
	// GitHub inserts newlines every 60 characters in base64 content.
	wrapped := encoded[:10] + "\n" + encoded[10:20] + "\r\n" + encoded[20:]

	var gotPath, gotQuery string
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		gotQuery = r.URL.RawQuery
		fmt.Fprintf(w, `{"type":"file","encoding":"base64","size":%d,"content":%q}`, len(wantBody), wrapped)
	}))

	got, found, err := c.ReadRepoFile(context.Background(), "o/r", "feat/ref+1", "dir/my file.toml", 64<<10)
	if err != nil {
		t.Fatalf("ReadRepoFile() error = %v", err)
	}
	if !found {
		t.Fatal("ReadRepoFile() found = false, want true")
	}
	if string(got) != wantBody {
		t.Errorf("ReadRepoFile() = %q, want %q", string(got), wantBody)
	}
	if gotPath != "/repos/o/r/contents/dir/my%20file.toml" {
		t.Errorf("EscapedPath = %q, want /repos/o/r/contents/dir/my%%20file.toml", gotPath)
	}
	if gotQuery != "ref=feat%2Fref%2B1" {
		t.Errorf("RawQuery = %q, want ref=feat%%2Fref%%2B1", gotQuery)
	}
}

func TestReadRepoFileHandlesEmptyFileCleanly(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty content with base64", `{"type":"file","encoding":"base64","size":0,"content":""}`},
		{"empty content with empty encoding", `{"type":"file","encoding":"","size":0,"content":""}`},
		{"empty content with none encoding", `{"type":"file","encoding":"none","size":0,"content":""}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			got, found, err := c.ReadRepoFile(context.Background(), "o/r", "abc123", ".reviewd.toml", 64<<10)
			if err != nil {
				t.Fatalf("ReadRepoFile() error = %v", err)
			}
			if !found || len(got) != 0 {
				t.Fatalf("ReadRepoFile() = (%q, %v), want empty found=true", string(got), found)
			}
		})
	}
}

func TestReadRepoFileReturnsNotFoundCleanly(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
	}))
	got, found, err := c.ReadRepoFile(context.Background(), "o/r", "abc123", ".reviewd.toml", 64<<10)
	if err != nil {
		t.Fatalf("ReadRepoFile() error = %v, want nil on 404", err)
	}
	if found || got != nil {
		t.Fatalf("ReadRepoFile() = (%v, %v), want (nil, false)", got, found)
	}
}

func TestReadRepoFilePreservesTransientAndRateLimitErrors(t *testing.T) {
	t.Run("rate limit", func(t *testing.T) {
		c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		_, found, err := c.ReadRepoFile(context.Background(), "o/r", "abc123", ".reviewd.toml", 64<<10)
		var rl *RateLimitError
		if found || !errors.As(err, &rl) {
			t.Fatalf("ReadRepoFile() = (found=%v, err=%v), want *RateLimitError", found, err)
		}
	})

	t.Run("403 non-size auth error stays APIError", func(t *testing.T) {
		c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"message":"Resource not accessible by integration"}`)
		}))
		_, found, err := c.ReadRepoFile(context.Background(), "o/r", "abc123", ".reviewd.toml", 64<<10)
		var api *APIError
		if found || !errors.As(err, &api) || api.Status != http.StatusForbidden || errors.Is(err, ErrUnusableRepoFile) {
			t.Fatalf("ReadRepoFile() = (found=%v, err=%v), want plain 403 *APIError", found, err)
		}
	})

	t.Run("502 APIError", func(t *testing.T) {
		c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, `{"message":"bad gateway"}`)
		}))
		_, found, err := c.ReadRepoFile(context.Background(), "o/r", "abc123", ".reviewd.toml", 64<<10)
		var api *APIError
		if found || !errors.As(err, &api) || api.Status != http.StatusBadGateway {
			t.Fatalf("ReadRepoFile() = (found=%v, err=%v), want 502 *APIError", found, err)
		}
	})
}

func TestReadRepoFileRejectsUnusableEntries(t *testing.T) {
	oversizeEncoded := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	cases := []struct {
		name     string
		body     string
		maxBytes int64
	}{
		{"directory array", `[{"name":"a.go","type":"file"}]`, 64 << 10},
		{"symlink type", `{"type":"symlink","encoding":"base64","size":4,"content":"YS5nbw=="}`, 64 << 10},
		{"submodule type", `{"type":"submodule","size":0,"content":""}`, 64 << 10},
		{"reported size exceeds maxBytes", `{"type":"file","encoding":"base64","size":100,"content":"YWJj"}`, 10},
		{"negative size", `{"type":"file","encoding":"base64","size":-1,"content":"YWJj"}`, 64 << 10},
		{"unsupported encoding", `{"type":"file","encoding":"none","size":5,"content":"hello"}`, 64 << 10},
		{"empty content with nonzero size", `{"type":"file","encoding":"base64","size":5,"content":""}`, 64 << 10},
		{"decoded size exceeds maxBytes", fmt.Sprintf(`{"type":"file","encoding":"base64","size":4,"content":%q}`, oversizeEncoded), 8},
		{"invalid base64", `{"type":"file","encoding":"base64","size":4,"content":"!!!not-base64!!!"}`, 64 << 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			got, found, err := c.ReadRepoFile(context.Background(), "o/r", "abc123", ".reviewd.toml", tc.maxBytes)
			if found || got != nil || !errors.Is(err, ErrUnusableRepoFile) {
				t.Fatalf("ReadRepoFile() = (%v, %v, %v), want ErrUnusableRepoFile", got, found, err)
			}
		})
	}
	t.Run("403 Contents API too_large blob", func(t *testing.T) {
		c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"message":"This API returns blobs up to 1 MB in size. The requested blob is too large to fetch via the API, but you can use the Git Data API to request blobs up to 100 MB in size.","errors":[{"resource":"Blob","field":"data","code":"too_large"}]}`)
		}))
		got, found, err := c.ReadRepoFile(context.Background(), "o/r", "abc123", ".reviewd.toml", 64<<10)
		if found || got != nil || !errors.Is(err, ErrUnusableRepoFile) {
			t.Fatalf("ReadRepoFile() = (%v, %v, %v), want ErrUnusableRepoFile on 403 too_large", got, found, err)
		}
	})
}

func TestReadRepoFileValidatesInputs(t *testing.T) {
	hit := false
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	}))
	cases := []struct {
		name     string
		repo     string
		ref      string
		path     string
		maxBytes int64
	}{
		{"empty repo", "", "abc", ".reviewd.toml", 1024},
		{"repo missing slash", "owneronly", "abc", ".reviewd.toml", 1024},
		{"repo with extra slash", "a/b/c", "abc", ".reviewd.toml", 1024},
		{"repo with query", "o/r?x=1", "abc", ".reviewd.toml", 1024},
		{"repo dotdot owner", "../evil", "abc", ".reviewd.toml", 1024},
		{"repo dot owner", "./r", "abc", ".reviewd.toml", 1024},
		{"repo dotdot name", "o/..", "abc", ".reviewd.toml", 1024},
		{"repo dot name", "o/.", "abc", ".reviewd.toml", 1024},
		{"repo backslash", `o/r\x`, "abc", ".reviewd.toml", 1024},
		{"repo percent escape", "o/r%2f..", "abc", ".reviewd.toml", 1024},
		{"empty ref", "o/r", "", ".reviewd.toml", 1024},
		{"ref with newline", "o/r", "abc\ndef", ".reviewd.toml", 1024},
		{"empty path", "o/r", "abc", "", 1024},
		{"leading slash", "o/r", "abc", "/.reviewd.toml", 1024},
		{"trailing slash", "o/r", "abc", "dir/", 1024},
		{"dotdot segment", "o/r", "abc", "../secret", 1024},
		{"nested dotdot", "o/r", "abc", "a/../b", 1024},
		{"dot segment", "o/r", "abc", "./.reviewd.toml", 1024},
		{"double slash", "o/r", "abc", "a//b", 1024},
		{"query in path", "o/r", "abc", ".reviewd.toml?ref=evil", 1024},
		{"fragment in path", "o/r", "abc", ".reviewd.toml#frag", 1024},
		{"backslash in path", "o/r", "abc", `a\b`, 1024},
		{"negative maxBytes", "o/r", "abc", ".reviewd.toml", -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, found, err := c.ReadRepoFile(context.Background(), tc.repo, tc.ref, tc.path, tc.maxBytes)
			if err == nil || found {
				t.Fatalf("ReadRepoFile(%q, %q, %q, %d) = (found=%v, err=%v), want error", tc.repo, tc.ref, tc.path, tc.maxBytes, found, err)
			}
			if errors.Is(err, ErrUnusableRepoFile) {
				t.Errorf("input validation error %v must not wrap ErrUnusableRepoFile", err)
			}
			if strings.Contains(err.Error(), testToken) {
				t.Errorf("error leaked token: %v", err)
			}
		})
	}
	if hit {
		t.Error("invalid input made an HTTP request")
	}
}
