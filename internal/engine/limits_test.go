package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// envEngine writes a fake CLI that records the limit and Go cache variables it
// was started with.
func envEngine(t *testing.T) (bin, logFile string) {
	t.Helper()
	dir := t.TempDir()
	bin, logFile = filepath.Join(dir, "cli"), filepath.Join(dir, "env.log")
	script := "#!/bin/sh\n" +
		"printf 'GOMAXPROCS=%s\\n' \"${GOMAXPROCS-unset}\" > " + logFile + "\n" +
		"printf 'GOMODCACHE=%s\\n' \"${GOMODCACHE-unset}\" >> " + logFile + "\n" +
		"printf 'GOCACHE=%s\\n' \"${GOCACHE-unset}\" >> " + logFile + "\n" +
		"printf 'OPENCODE_CONFIG=%s\\n' \"${OPENCODE_CONFIG-unset}\" >> " + logFile + "\n" +
		"cat >/dev/null\n" +
		"echo '{}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, logFile
}

func TestEveryAdapterPassesTheProcessorCapToItsSubprocess(t *testing.T) {
	// Values inherited from the daemon's environment are not on the allowlist,
	// so only the request decides what the engine sees.
	t.Setenv("GOMAXPROCS", "97")
	t.Setenv("GOMODCACHE", "/host/gomod")
	t.Setenv("GOCACHE", "/host/gocache")
	for _, name := range Names() {
		if len(Binaries(name)) == 0 {
			continue
		}
		for _, tc := range []struct {
			procs   int
			mod     string
			build   string
			wantAll []string
		}{
			{
				procs: 3, mod: "/cache/gomod-abc", build: "/work/scratch/gocache",
				wantAll: []string{
					"GOMAXPROCS=3\n",
					"GOMODCACHE=/cache/gomod-abc\n",
					"GOCACHE=/work/scratch/gocache\n",
				},
			},
			{
				procs: 0, mod: "", build: "",
				wantAll: []string{
					"GOMAXPROCS=unset\n",
					"GOMODCACHE=unset\n",
					"GOCACHE=unset\n",
				},
			},
			{
				procs: 0, mod: "/cache/gomod-only", build: "",
				wantAll: []string{
					"GOMAXPROCS=unset\n",
					"GOMODCACHE=/cache/gomod-only\n",
					"GOCACHE=unset\n",
				},
			},
		} {
			bin, logFile := envEngine(t)
			e, err := New(name, bin)
			if err != nil {
				t.Fatal(err)
			}
			req := Request{
				Workspace:  t.TempDir(),
				Prompt:     "p",
				RunChecks:  true,
				MaxProcs:   tc.procs,
				GoModCache: tc.mod,
				GoCache:    tc.build,
			}
			if _, err := e.Review(context.Background(), req); err != nil {
				t.Fatalf("%s: Review() error = %v", name, err)
			}
			got := readLog(t, logFile)
			for _, want := range tc.wantAll {
				if !strings.Contains(got, want) {
					t.Errorf("%s with %+v: environment = %q, want %q", name, tc, got, want)
				}
			}
			if name == "opencode" && strings.Contains(got, "OPENCODE_CONFIG=unset") {
				t.Errorf("opencode lost its permission config:\n%s", got)
			}
		}
	}
}

// TestShellSandboxedOnlyForEnginesStartedWithTheNetworkClosed keeps unknown
// and unconfined engines on the cautious prompt.
func TestShellSandboxedOnlyForEnginesStartedWithTheNetworkClosed(t *testing.T) {
	want := map[string]bool{"muse": true, "codex": true, "agy": true}
	for _, name := range append(Names(), "", "bogus") {
		if got := ShellSandboxed(name); got != want[name] {
			t.Errorf("ShellSandboxed(%q) = %v, want %v", name, got, want[name])
		}
	}
}
