package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// TestConfiguredTimeoutAndSoloConcurrencyReachTheEngine runs a single review
// through the real wiring with max_concurrent_reviews set high and verifies
// that a solo in-flight review gets the full host CPU budget rather than being
// divided by the configured concurrency cap.
func TestConfiguredTimeoutAndSoloConcurrencyReachTheEngine(t *testing.T) {
	for _, maxConc := range []int{1, 16} {
		t.Run(fmt.Sprint(maxConc), func(t *testing.T) {
			e := newEnv(t)
			dir := t.TempDir()
			bin, log := filepath.Join(dir, "muse"), filepath.Join(dir, "muse.log")
			script := `#!/bin/sh
pf=""; prev=""
for a in "$@"; do
  [ "$prev" = "--prompt-file" ] && pf="$a"
  prev="$a"
done
{ echo "PROCS=${GOMAXPROCS-unset}"; cat "$pf"; } > ` + log + `
echo '{"verdict":"fake muse","proof_tier":"unit","summary":[],"proof":[{"requirement":"focused-tests","status":"satisfied","evidence":"fake"}],"not_checked":[],"findings":[]}'
`
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			lp := e.opts.LookPath
			e.opts.LookPath = func(n string) (string, error) {
				if n == "muse" {
					return bin, nil
				}
				return lp(n)
			}
			cfg := testConfig(t, e.state, fmt.Sprintf("run_checks = true\nreview_timeout_minutes = 44\nmax_concurrent_reviews = %d", maxConc))
			cfg.Defaults.Engine = "muse"
			cfg.Targets[0].Engine = ""
			a, err := New(context.Background(), cfg, e.opts)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			if st, err := a.Once(context.Background()); err != nil || st.Reviewed != 1 {
				t.Fatalf("Once() = %+v, %v", st, err)
			}
			b, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			got := string(b)
			if want := fmt.Sprintf("PROCS=%d\n", max(2, runtime.NumCPU())); !strings.HasPrefix(got, want) {
				first, _, _ := strings.Cut(got, "\n")
				t.Errorf("solo review with max_concurrent_reviews=%d: engine environment = %q, want %q", maxConc, first, want)
			}
			if !strings.Contains(got, "44 minutes") {
				t.Error("the prompt does not state the configured 44 minute timeout")
			}
		})
	}
}

// TestConcurrentReviewsShareGOMAXPROCSDynamically runs two PRs simultaneously
// with max_concurrent_reviews = 8 and verifies both receive CPUs/2 (at least 2)
// based on live in-flight count rather than CPUs/8.
func TestConcurrentReviewsShareGOMAXPROCSDynamically(t *testing.T) {
	remote, base, head7, head8 := gitRemoteTwoPRs(t)
	var entered atomic.Int32
	bothEntered := make(chan struct{})
	var closeOnce sync.Once
	var mu sync.Mutex
	var posted int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/user":
			fmt.Fprint(w, `{"login":"reviewd-bot"}`)
		case p == "/orgs/o/repos":
			fmt.Fprint(w, `[{"full_name":"o/r"}]`)
		case p == "/repos/o/r":
			fmt.Fprint(w, `{"full_name":"o/r","default_branch":"main"}`)
		case p == "/repos/o/r/pulls" && r.Method == http.MethodGet:
			fmt.Fprintf(w, `[{"number":7,"title":"p7","head":{"sha":%q},"base":{"ref":"main"},"user":{"login":"a"}},{"number":8,"title":"p8","head":{"sha":%q},"base":{"ref":"main"},"user":{"login":"a"}}]`, head7, head8)
		case (p == "/repos/o/r/pulls/7" || p == "/repos/o/r/pulls/8") && strings.Contains(r.Header.Get("Accept"), "diff"):
			fmt.Fprint(w, "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n package a\n+var added = 2\n")
		case p == "/repos/o/r/pulls/7":
			fmt.Fprintf(w, `{"number":7,"state":"open","title":"p7","body":"b","changed_files":1,"additions":1,"deletions":0,"head":{"sha":%q,"repo":{"id":9,"full_name":"o/r"}},"base":{"sha":%q,"ref":"main","repo":{"id":9,"full_name":"o/r"}},"user":{"login":"a"}}`, head7, base)
		case p == "/repos/o/r/pulls/8":
			fmt.Fprintf(w, `{"number":8,"state":"open","title":"p8","body":"b","changed_files":1,"additions":1,"deletions":0,"head":{"sha":%q,"repo":{"id":9,"full_name":"o/r"}},"base":{"sha":%q,"ref":"main","repo":{"id":9,"full_name":"o/r"}},"user":{"login":"a"}}`, head8, base)
		case p == "/repos/o/r/pulls/7/files" || p == "/repos/o/r/pulls/8/files":
			// Hold until both PR workers are actively in flight.
			if entered.Add(1) == 2 {
				closeOnce.Do(func() { close(bothEntered) })
			}
			select {
			case <-bothEntered:
			case <-r.Context().Done():
				return
			}
			fmt.Fprint(w, `[{"filename":"a.go","status":"modified","additions":1,"deletions":0,"patch":"@@ -1 +1,2 @@\n package a\n+var added = 2"}]`)
		case strings.HasSuffix(p, "/check-runs"):
			fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
		case strings.HasSuffix(p, "/actions/runs"):
			fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
		case strings.HasSuffix(p, "/comments"):
			fmt.Fprint(w, `[]`)
		case strings.HasSuffix(p, "/reviews") && r.Method == http.MethodGet:
			fmt.Fprint(w, `[]`)
		case strings.HasSuffix(p, "/reviews") && r.Method == http.MethodPost:
			mu.Lock()
			posted++
			id := 100 + posted
			mu.Unlock()
			fmt.Fprintf(w, `{"id":%d}`, id)
		case strings.HasSuffix(p, "/reactions"):
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":1}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	bin := filepath.Join(dir, "muse")
	procsDir := filepath.Join(dir, "procs")
	if err := os.MkdirAll(procsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Each fake muse records its GOMAXPROCS into a unique file and waits until
	// both files exist so neither review leaves inFlight before the other samples.
	script := `#!/bin/sh
f="` + procsDir + `/$$.txt"
printf '%s' "${GOMAXPROCS-unset}" > "$f"
i=0
while [ "$(ls "` + procsDir + `" | wc -l)" -lt 2 ] && [ "$i" -lt 250 ]; do
  sleep 0.02
  i=$((i + 1))
done
echo '{"verdict":"fake muse","proof_tier":"unit","summary":[],"proof":[{"requirement":"focused-tests","status":"satisfied","evidence":"fake"}],"not_checked":[],"findings":[]}'
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	e := newEnv(t)
	e.opts.APIBase = srv.URL
	e.opts.RemoteURL = func(string) string { return "file://" + remote }
	lp := e.opts.LookPath
	e.opts.LookPath = func(n string) (string, error) {
		if n == "muse" {
			return bin, nil
		}
		return lp(n)
	}

	cfg := testConfig(t, e.state, "run_checks = true\nmax_concurrent_reviews = 8")
	cfg.Defaults.Engine = "muse"
	cfg.Targets[0].Engine = ""
	a, err := New(context.Background(), cfg, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	st, err := a.Once(context.Background())
	if err != nil || st.Reviewed != 2 {
		t.Fatalf("Once() = %+v, %v, want 2 reviewed", st, err)
	}
	entries, err := os.ReadDir(procsDir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("recorded %d engine runs, want 2: %v", len(entries), err)
	}
	want := strconv.Itoa(max(2, runtime.NumCPU()/2))
	for _, ent := range entries {
		b, err := os.ReadFile(filepath.Join(procsDir, ent.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != want {
			t.Errorf("concurrent review %s saw GOMAXPROCS=%q, want %q", ent.Name(), b, want)
		}
	}
}

func gitRemoteTwoPRs(t *testing.T) (dir, base, head7, head8 string) {
	t.Helper()
	dir, base, head7 = gitRemote(t)
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\nvar added = 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-q", "-m", "head8")
	head8 = run("rev-parse", "HEAD")
	run("update-ref", "refs/pull/8/head", head8)
	return dir, base, head7, head8
}
