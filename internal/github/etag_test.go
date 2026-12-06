package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestListOpenPRsUsesETagAndHandles304WithDefensiveCopy(t *testing.T) {
	var calls atomic.Int32
	var gotIfNoneMatch []string
	var mu sync.Mutex

	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		mu.Lock()
		gotIfNoneMatch = append(gotIfNoneMatch, r.Header.Get("If-None-Match"))
		mu.Unlock()
		switch n {
		case 1:
			w.Header().Set("ETag", `W/"v1-abc"`)
			fmt.Fprint(w, `[{"number":10,"title":"initial","head":{"sha":"sha1"},"base":{"ref":"main"},"user":{"login":"alice"}}]`)
		case 2, 3:
			if r.Header.Get("If-None-Match") != `W/"v1-abc"` {
				t.Errorf("call %d If-None-Match = %q, want %q", n, r.Header.Get("If-None-Match"), `W/"v1-abc"`)
			}
			w.WriteHeader(http.StatusNotModified)
		case 4:
			w.Header().Set("ETag", `"v2-def"`)
			fmt.Fprint(w, `[{"number":11,"title":"updated","head":{"sha":"sha2"},"base":{"ref":"main"},"user":{"login":"bob"}}]`)
		case 5:
			if r.Header.Get("If-None-Match") != `"v2-def"` {
				t.Errorf("call %d If-None-Match = %q, want %q", n, r.Header.Get("If-None-Match"), `"v2-def"`)
			}
			w.WriteHeader(http.StatusNotModified)
		default:
			t.Errorf("unexpected call %d", n)
		}
	}))

	prs1, err := c.ListOpenPRs(context.Background(), "Org/Repo")
	if err != nil {
		t.Fatalf("call 1 error = %v", err)
	}
	if len(prs1) != 1 || prs1[0].Number != 10 || prs1[0].Title != "initial" {
		t.Fatalf("call 1 prs = %+v", prs1)
	}
	// Mutate returned slice to verify defensive copy on write.
	prs1[0].Title = "mutated-by-caller-1"
	prs1[0].Number = 999

	// Case-insensitive repo lookup should reuse cached ETag and return clean copy.
	prs2, err := c.ListOpenPRs(context.Background(), "org/repo")
	if err != nil {
		t.Fatalf("call 2 error = %v", err)
	}
	if len(prs2) != 1 || prs2[0].Number != 10 || prs2[0].Title != "initial" {
		t.Fatalf("call 2 prs = %+v, want unmutated cached PR 10", prs2)
	}
	// Mutate the 304 slice as well to verify defensive copy on read.
	prs2[0].Title = "mutated-by-caller-2"

	prs3, err := c.ListOpenPRs(context.Background(), "org/repo")
	if err != nil {
		t.Fatalf("call 3 error = %v", err)
	}
	if len(prs3) != 1 || prs3[0].Title != "initial" {
		t.Fatalf("call 3 prs = %+v, want unmutated cached PR 10", prs3)
	}

	prs4, err := c.ListOpenPRs(context.Background(), "org/repo")
	if err != nil {
		t.Fatalf("call 4 error = %v", err)
	}
	if len(prs4) != 1 || prs4[0].Number != 11 || prs4[0].Title != "updated" {
		t.Fatalf("call 4 prs = %+v, want PR 11", prs4)
	}

	prs5, err := c.ListOpenPRs(context.Background(), "org/repo")
	if err != nil {
		t.Fatalf("call 5 error = %v", err)
	}
	if len(prs5) != 1 || prs5[0].Number != 11 || prs5[0].Title != "updated" {
		t.Fatalf("call 5 prs = %+v, want cached PR 11", prs5)
	}

	if gotIfNoneMatch[0] != "" {
		t.Errorf("first call sent If-None-Match = %q, want empty", gotIfNoneMatch[0])
	}
}

func TestListOpenPRsCachesEmptyListWithETag(t *testing.T) {
	var calls atomic.Int32
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("ETag", `"empty-1"`)
			fmt.Fprint(w, `[]`)
			return
		}
		if r.Header.Get("If-None-Match") != `"empty-1"` {
			t.Errorf("If-None-Match = %q, want %q", r.Header.Get("If-None-Match"), `"empty-1"`)
		}
		w.WriteHeader(http.StatusNotModified)
	}))

	prs1, err := c.ListOpenPRs(context.Background(), "o/empty")
	if err != nil || len(prs1) != 0 || prs1 == nil {
		t.Fatalf("call 1 = (%#v, %v), want empty non-nil slice", prs1, err)
	}
	prs2, err := c.ListOpenPRs(context.Background(), "o/empty")
	if err != nil || len(prs2) != 0 || prs2 == nil {
		t.Fatalf("call 2 = (%#v, %v), want empty non-nil slice on 304", prs2, err)
	}
}

func TestListOpenPRsDeletesStaleCacheOnMultiPageOrMissingETag(t *testing.T) {
	t.Run("transition to multi-page clears cache", func(t *testing.T) {
		var srvURL string
		var phase atomic.Int32
		var seenIfNoneMatch []string

		c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "2" {
				if r.Header.Get("If-None-Match") != "" {
					t.Errorf("page 2 must not send If-None-Match, got %q", r.Header.Get("If-None-Match"))
				}
				fmt.Fprint(w, `[{"number":2,"title":"p2","head":{"sha":"s2"},"base":{"ref":"main"},"user":{"login":"u"}}]`)
				return
			}
			seenIfNoneMatch = append(seenIfNoneMatch, r.Header.Get("If-None-Match"))
			switch phase.Add(1) {
			case 1:
				w.Header().Set("ETag", `"single-v1"`)
				fmt.Fprint(w, `[{"number":1,"title":"p1","head":{"sha":"s1"},"base":{"ref":"main"},"user":{"login":"u"}}]`)
			case 2:
				w.Header().Set("ETag", `"multi-v2"`)
				w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/pulls?state=open&per_page=100&page=2>; rel="next"`, srvURL))
				fmt.Fprint(w, `[{"number":1,"title":"p1","head":{"sha":"s1"},"base":{"ref":"main"},"user":{"login":"u"}}]`)
			case 3:
				fmt.Fprint(w, `[{"number":3,"title":"p3","head":{"sha":"s3"},"base":{"ref":"main"},"user":{"login":"u"}}]`)
			}
		}))
		srvURL = c.baseURL

		if _, err := c.ListOpenPRs(context.Background(), "o/r"); err != nil {
			t.Fatalf("call 1 error = %v", err)
		}
		prs2, err := c.ListOpenPRs(context.Background(), "o/r")
		if err != nil {
			t.Fatalf("call 2 error = %v", err)
		}
		if len(prs2) != 2 || prs2[0].Number != 1 || prs2[1].Number != 2 {
			t.Fatalf("call 2 prs = %+v, want PRs 1 and 2 across two pages", prs2)
		}
		if _, err := c.ListOpenPRs(context.Background(), "o/r"); err != nil {
			t.Fatalf("call 3 error = %v", err)
		}
		if len(seenIfNoneMatch) != 3 || seenIfNoneMatch[0] != "" || seenIfNoneMatch[1] != `"single-v1"` || seenIfNoneMatch[2] != "" {
			t.Errorf("If-None-Match history = %q, want [\"\", \"\\\"single-v1\\\"\", \"\"]", seenIfNoneMatch)
		}
	})

	t.Run("200 without ETag clears stale cache", func(t *testing.T) {
		var phase atomic.Int32
		var seenIfNoneMatch []string

		c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seenIfNoneMatch = append(seenIfNoneMatch, r.Header.Get("If-None-Match"))
			switch phase.Add(1) {
			case 1:
				w.Header().Set("ETag", `"v1"`)
				fmt.Fprint(w, `[{"number":1,"title":"p1","head":{"sha":"s1"},"base":{"ref":"main"},"user":{"login":"u"}}]`)
			case 2:
				// No ETag header on 200 response.
				fmt.Fprint(w, `[{"number":2,"title":"p2","head":{"sha":"s2"},"base":{"ref":"main"},"user":{"login":"u"}}]`)
			case 3:
				fmt.Fprint(w, `[{"number":3,"title":"p3","head":{"sha":"s3"},"base":{"ref":"main"},"user":{"login":"u"}}]`)
			}
		}))

		for i := range 3 {
			if _, err := c.ListOpenPRs(context.Background(), "o/r"); err != nil {
				t.Fatalf("call %d error = %v", i+1, err)
			}
		}
		if len(seenIfNoneMatch) != 3 || seenIfNoneMatch[0] != "" || seenIfNoneMatch[1] != `"v1"` || seenIfNoneMatch[2] != "" {
			t.Errorf("If-None-Match history = %q, want [\"\", \"\\\"v1\\\"\", \"\"]", seenIfNoneMatch)
		}
	})
}

func TestListOpenPRsDoesNotCacheErrorsAndPreservesSecurity(t *testing.T) {
	t.Run("errors and rate limits are not cached and preserve prior ETag", func(t *testing.T) {
		var phase atomic.Int32
		c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch phase.Add(1) {
			case 1:
				w.Header().Set("ETag", `"good-1"`)
				fmt.Fprint(w, `[{"number":5,"title":"ok","head":{"sha":"s5"},"base":{"ref":"main"},"user":{"login":"u"}}]`)
			case 2:
				w.Header().Set("ETag", `"err-etag"`)
				w.Header().Set("Retry-After", "10")
				w.WriteHeader(http.StatusTooManyRequests)
			case 3:
				w.Header().Set("ETag", `"err-500"`)
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprintf(w, "token leak %s", testToken)
			case 4:
				if r.Header.Get("If-None-Match") != `"good-1"` {
					t.Errorf("call 4 If-None-Match = %q, want %q", r.Header.Get("If-None-Match"), `"good-1"`)
				}
				w.WriteHeader(http.StatusNotModified)
			}
		}))

		if _, err := c.ListOpenPRs(context.Background(), "o/r"); err != nil {
			t.Fatalf("call 1 error = %v", err)
		}
		_, err := c.ListOpenPRs(context.Background(), "o/r")
		var rl *RateLimitError
		if !errors.As(err, &rl) {
			t.Fatalf("call 2 error = %v, want *RateLimitError", err)
		}
		_, err = c.ListOpenPRs(context.Background(), "o/r")
		var api *APIError
		if !errors.As(err, &api) || api.Status != http.StatusInternalServerError {
			t.Fatalf("call 3 error = %v, want 500 *APIError", err)
		}
		if strings.Contains(err.Error(), testToken) {
			t.Fatalf("error text leaks token: %q", err)
		}
		prs, err := c.ListOpenPRs(context.Background(), "o/r")
		if err != nil || len(prs) != 1 || prs[0].Number != 5 {
			t.Fatalf("call 4 = (%+v, %v), want cached PR 5", prs, err)
		}
	})

	t.Run("unexpected 304 without cached ETag is an APIError", func(t *testing.T) {
		c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotModified)
		}))
		_, err := c.ListOpenPRs(context.Background(), "o/r")
		var api *APIError
		if !errors.As(err, &api) || api.Status != http.StatusNotModified {
			t.Fatalf("error = %v, want 304 *APIError", err)
		}
	})

	t.Run("cross-host next link refused on ListOpenPRs", func(t *testing.T) {
		evilHit := false
		evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			evilHit = true
			fmt.Fprint(w, `[]`)
		}))
		defer evil.Close()

		c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Link", fmt.Sprintf(`<%s/steal>; rel="next"`, evil.URL))
			fmt.Fprint(w, `[{"number":1,"title":"p1","head":{"sha":"s1"},"base":{"ref":"main"},"user":{"login":"u"}}]`)
		}))
		if _, err := c.ListOpenPRs(context.Background(), "o/r"); err == nil {
			t.Fatal("ListOpenPRs() succeeded, want error on cross-host next link")
		}
		if evilHit {
			t.Error("client contacted foreign host on pagination link")
		}
	})
}

func TestListOpenPRsCacheIsBounded(t *testing.T) {
	var seen sync.Map
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.URL.Path, r.Header.Get("If-None-Match"))
		w.Header().Set("ETag", fmt.Sprintf(`"etag-%s"`, r.URL.Path))
		fmt.Fprint(w, `[]`)
	}))
	c.openPRs.maxEntries = 3

	for _, repo := range []string{"o/r1", "o/r2", "o/r3", "o/r4"} {
		if _, err := c.ListOpenPRs(context.Background(), repo); err != nil {
			t.Fatalf("ListOpenPRs(%s) error = %v", repo, err)
		}
	}
	if got := c.openPRs.len(); got != 3 {
		t.Fatalf("cache size = %d, want 3 (bounded)", got)
	}
	// r1 was oldest and should have been evicted; requesting it again must not send If-None-Match.
	if _, err := c.ListOpenPRs(context.Background(), "o/r1"); err != nil {
		t.Fatalf("re-fetch o/r1 error = %v", err)
	}
	if v, _ := seen.Load("/repos/o/r1/pulls"); v != "" {
		t.Errorf("evicted repo o/r1 sent If-None-Match = %q, want empty", v)
	}
}

func TestListOpenPRsConcurrentCacheAccessIsRaceFree(t *testing.T) {
	var seq atomic.Int32
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := seq.Add(1)
		if r.Header.Get("If-None-Match") != "" && n%2 == 0 {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"e-%d"`, n))
		fmt.Fprintf(w, `[{"number":%d,"title":"pr","head":{"sha":"s"},"base":{"ref":"main"},"user":{"login":"u"}}]`, n)
	}))
	c.openPRs.maxEntries = 4

	var wg sync.WaitGroup
	for g := range 12 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			repo := fmt.Sprintf("o/r%d", id%6)
			for range 10 {
				prs, err := c.ListOpenPRs(context.Background(), repo)
				if err != nil {
					t.Errorf("ListOpenPRs(%s) error = %v", repo, err)
					return
				}
				if len(prs) > 0 {
					prs[0].Title = "mutated"
				}
			}
		}(g)
	}
	wg.Wait()
}
