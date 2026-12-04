package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestConfiguredTimeoutAndConcurrencyReachTheEngine runs one review through the
// real wiring, with a fake muse that records its environment and prompt.
func TestConfiguredTimeoutAndConcurrencyReachTheEngine(t *testing.T) {
	for _, reviews := range []int{1, 16} {
		t.Run(fmt.Sprint(reviews), func(t *testing.T) {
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
			cfg := testConfig(t, e.state, fmt.Sprintf("run_checks = true\nreview_timeout_minutes = 44\nmax_concurrent_reviews = %d", reviews))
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
			if want := fmt.Sprintf("PROCS=%d\n", max(2, runtime.NumCPU()/reviews)); !strings.HasPrefix(got, want) {
				first, _, _ := strings.Cut(got, "\n")
				t.Errorf("engine environment = %q, want %q", first, want)
			}
			if !strings.Contains(got, "44 minutes") {
				t.Error("the prompt does not state the configured 44 minute timeout")
			}
		})
	}
}
