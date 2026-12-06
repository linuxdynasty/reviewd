package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAppWiresPollConcurrencyFromConfig(t *testing.T) {
	tests := []struct {
		name  string
		extra string
		want  int
	}{
		{name: "default", extra: "", want: 8},
		{name: "serial override", extra: "poll_concurrency = 1", want: 1},
		{name: "max override", extra: "poll_concurrency = 16", want: 16},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			cfg := testConfig(t, e.state, tc.extra)
			a, err := New(context.Background(), cfg, e.opts)
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			defer a.Close()

			if a.poller.PollConcurrency != tc.want {
				t.Errorf("a.poller.PollConcurrency = %d, want %d", a.poller.PollConcurrency, tc.want)
			}
		})
	}
}

func TestAppPollConcurrencyControlsRuntimeListingParallelism(t *testing.T) {
	const repoCount = 16
	var repoEntries []string
	for i := range repoCount {
		repoEntries = append(repoEntries, fmt.Sprintf(`{"full_name":"o/r%d"}`, i))
	}
	orgPayload := "[" + strings.Join(repoEntries, ",") + "]"

	cases := []struct {
		name     string
		setting  int
		wantPeak int32
		hold     time.Duration
	}{
		{name: "serial poll_concurrency=1", setting: 1, wantPeak: 1, hold: 10 * time.Millisecond},
		{name: "concurrent poll_concurrency=3", setting: 3, wantPeak: 3, hold: 60 * time.Millisecond},
		{name: "high poll_concurrency=12", setting: 12, wantPeak: 12, hold: 60 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var inFlight, peak atomic.Int32

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/user":
					fmt.Fprint(w, `{"login":"reviewd-bot"}`)
				case r.URL.Path == "/orgs/o/repos":
					fmt.Fprint(w, orgPayload)
				case strings.HasPrefix(r.URL.Path, "/repos/o/r") && strings.HasSuffix(r.URL.Path, "/pulls"):
					cur := inFlight.Add(1)
					defer inFlight.Add(-1)
					for {
						old := peak.Load()
						if cur <= old || peak.CompareAndSwap(old, cur) {
							break
						}
					}
					// Hold every request for a fixed window (with no early release at
					// wantPeak) so both under-concurrency and over-concurrency show up
					// reliably in peak.
					select {
					case <-time.After(tc.hold):
					case <-r.Context().Done():
						return
					}
					fmt.Fprint(w, `[]`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			state := t.TempDir()
			cfg := testConfig(t, state, fmt.Sprintf("poll_concurrency = %d", tc.setting))
			opts := Options{
				Home:     t.TempDir(),
				Getenv:   func(k string) string { return map[string]string{"GH_TOKEN": testToken}[k] },
				APIBase:  srv.URL,
				LookPath: func(n string) (string, error) { return "/usr/bin/" + n, nil },
				Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
			}
			a, err := New(context.Background(), cfg, opts)
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			defer a.Close()

			st, err := a.Once(context.Background())
			if err != nil {
				t.Fatalf("Once() error = %v", err)
			}
			if st.Repos != repoCount || st.RepoErrors != 0 {
				t.Fatalf("stats = %+v, want Repos=%d RepoErrors=0", st, repoCount)
			}
			if got := peak.Load(); got != tc.wantPeak {
				t.Errorf("peak concurrent repo listings = %d, want %d", got, tc.wantPeak)
			}
		})
	}
}
