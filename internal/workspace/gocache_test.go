package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeFakeGo creates a shell script standing in for the go binary.
func writeFakeGo(t *testing.T, body string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fake-go")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// newGoCacheManager returns a Manager whose Root is cleaned with removeTree so
// read-only 0555 GOMODCACHE snapshots do not fail t.TempDir's RemoveAll.
func newGoCacheManager(t *testing.T, r *remote) *Manager {
	t.Helper()
	m := newManager(t, r)
	t.Cleanup(func() { _ = removeTree(m.Root) })
	return m
}

func TestPrepareGoCacheSkipsNonGoRepoWithZeroGoInvocations(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base := r.commit("1", map[string]string{"README.md": "hello\n", "main.py": "print(1)\n"})
	head := r.commit("7", map[string]string{"main.py": "print(2)\n"})

	called := filepath.Join(t.TempDir(), "go-called")
	m := newGoCacheManager(t, r)
	m.Go = writeFakeGo(t, "echo \"$@\" >> "+called+"\nexit 1")

	co, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()

	gc := co.PrepareGoCache(context.Background(), base, true)
	if gc.ModCache != "" || gc.BuildCache != "" {
		t.Errorf("PrepareGoCache(non-Go) = %+v, want empty", gc)
	}
	if b, err := os.ReadFile(called); err == nil {
		t.Errorf("go was invoked for a non-Go repo:\n%s", b)
	}
}

func TestPrepareGoCacheWarmsRealGoModuleAndIsolatesCoWBuildCache(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base := r.commit("1", map[string]string{
		"go.mod": "module example.test/mod\n\ngo 1.22\n",
		"lib.go": "package mod\n\nfunc Value() int { return 1 }\n",
	})
	head := r.commit("7", map[string]string{
		"lib.go": "package mod\n\nfunc Value() int { return 2 }\n",
	})
	m := newGoCacheManager(t, r)

	co1, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	gc1 := co1.PrepareGoCache(context.Background(), base, true)
	if gc1.ModCache == "" || gc1.BuildCache == "" {
		t.Fatalf("PrepareGoCache() = %+v, want both ModCache and BuildCache", gc1)
	}
	if !strings.HasPrefix(gc1.BuildCache, co1.ScratchDir+string(filepath.Separator)) {
		t.Errorf("BuildCache %q must live inside ScratchDir %q", gc1.BuildCache, co1.ScratchDir)
	}
	// ModCache must be read-only (0555 dirs).
	info, err := os.Stat(gc1.ModCache)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o555 {
		t.Errorf("ModCache dir mode = %o, want 0555", info.Mode().Perm())
	}
	// Writing into the cloned BuildCache must not affect the shared daemon cache.
	poison := filepath.Join(gc1.BuildCache, "pr-poison")
	if err := os.WriteFile(poison, []byte("evil"), 0o600); err != nil {
		t.Fatal(err)
	}
	sharedBuild := filepath.Join(m.Root, "cache", "go", "o", "r", "gocache")
	if _, err := os.Stat(filepath.Join(sharedBuild, "pr-poison")); !os.IsNotExist(err) {
		t.Errorf("PR write leaked into shared gocache: %v", err)
	}
	co1.Close()

	// Second checkout on the same base hits the fast path.
	co2, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co2.Close()
	gc2 := co2.PrepareGoCache(context.Background(), base, true)
	if gc2.ModCache != gc1.ModCache {
		t.Errorf("fast path ModCache = %q, want %q", gc2.ModCache, gc1.ModCache)
	}
	if gc2.BuildCache == "" || gc2.BuildCache == gc1.BuildCache {
		t.Errorf("fast path BuildCache = %q, want a fresh clone under co2.ScratchDir", gc2.BuildCache)
	}
	if _, err := os.Stat(filepath.Join(gc2.BuildCache, "pr-poison")); !os.IsNotExist(err) {
		t.Error("poison from review 1 appeared in review 2's BuildCache")
	}
}

func TestPrepareGoCacheEnforcesAllowlistedTokenFreeEnvironment(t *testing.T) {
	t.Setenv("GH_TOKEN", "ghp_env_secret_must_not_leak")
	t.Setenv("GOROOT", "/stale/goroot")
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GONOSUMDB", "*")
	t.Setenv("GOPRIVATE", "internal.example/*")
	t.Setenv("GOINSECURE", "*")
	t.Setenv("GOFLAGS", "-mod=vendor")
	t.Setenv("CGO_CFLAGS_ALLOW", ".*")
	t.Setenv("GOPROXY", "https://proxy.example.test,direct")

	r := newRemote(t)
	base := r.commit("1", map[string]string{
		"go.mod": "module example.test/m\n\ngo 1.22\n",
		"go.sum": "example.test/dep v1.0.0 h1:abc=\n",
		"a.go":   "package m\n",
	})
	head := r.commit("7", map[string]string{"a.go": "package m\nvar x = 1\n"})

	envLog := filepath.Join(t.TempDir(), "env.log")
	m := newGoCacheManager(t, r)
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then
  echo "go1.27.4"
  exit 0
fi
env >> `+envLog+`
if [ "$1" = "mod" ] && [ "$2" = "download" ]; then
  mkdir -p "$GOMODCACHE/cache/download/dep"
  printf 'mod' > "$GOMODCACHE/cache/download/dep/file"
  exit 0
fi
if [ "$1" = "build" ] && [ "$2" = "-race" ]; then
  # Best-effort race build failure must not invalidate build_ok.
  exit 1
fi
if [ "$1" = "build" ]; then
  mkdir -p "$GOCACHE/00"
  printf 'obj' > "$GOCACHE/00/obj"
  exit 0
fi
exit 1
`)

	co, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()

	gc := co.PrepareGoCache(context.Background(), base, true)
	if gc.ModCache == "" || gc.BuildCache == "" {
		t.Fatalf("PrepareGoCache() = %+v, want both caches despite -race build failing", gc)
	}
	// Check downloaded file in ModCache is 0444.
	fi, err := os.Stat(filepath.Join(gc.ModCache, "cache", "download", "dep", "file"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o444 {
		t.Errorf("ModCache file mode = %o, want 0444", fi.Mode().Perm())
	}

	envBytes, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatal(err)
	}
	envText := string(envBytes)
	for _, banned := range []string{
		"GH_TOKEN=", "ghp_env_secret", secretToken,
		"GOROOT=", "GOSUMDB=", "GONOSUMDB=", "GOPRIVATE=",
		"GOINSECURE=", "GOFLAGS=", "CGO_CFLAGS_ALLOW=",
	} {
		if strings.Contains(envText, banned) {
			t.Errorf("go warm env leaked %q:\n%s", banned, envText)
		}
	}
	for _, required := range []string{
		"LC_ALL=C\n", "GOTOOLCHAIN=local\n", "GOMAXPROCS=",
		"GOPATH=", "GOTMPDIR=", "TMPDIR=", "GOMODCACHE=", "GOCACHE=",
		"GOPROXY=https://proxy.example.test,direct\n",
	} {
		if !strings.Contains(envText, required) {
			t.Errorf("go warm env missing %q:\n%s", required, envText)
		}
	}
}

func TestPrepareGoCacheDiscoversModulesWithDepthSkipAndCap(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	files := map[string]string{
		"go.mod":                "module root\n",
		"a/b/c/go.mod":          "module depth3\n",
		"a/b/c/d/go.mod":        "module depth4-too-deep\n",
		"vendor/x/go.mod":       "module vendored\n",
		"testdata/x/go.mod":     "module testdata\n",
		"node_modules/x/go.mod": "module nodemod\n",
		".hidden/go.mod":        "module hidden\n",
		"sub/.dot/go.mod":       "module nested-dot\n",
		"m01/go.mod":            "module m01\n",
		"m02/go.mod":            "module m02\n",
		"m03/go.mod":            "module m03\n",
		"m04/go.mod":            "module m04\n",
		"m05/go.mod":            "module m05\n",
		"m06/go.mod":            "module m06\n",
		"z/b/c/go.mod":          "module depth3-capped\n",
	}
	base := r.commit("1", files)
	head := r.commit("7", map[string]string{"README.md": "hi\n"})

	dirsLog := filepath.Join(t.TempDir(), "dirs.log")
	m := newGoCacheManager(t, r)
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then
  echo "go1.27.4"
  exit 0
fi
if [ "$1" = "mod" ] && [ "$2" = "download" ]; then
  pwd >> `+dirsLog+`
  exit 0
fi
if [ "$1" = "build" ]; then
  mkdir -p "$GOCACHE/00"
  printf 'x' > "$GOCACHE/00/x"
  exit 0
fi
`)

	co, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()

	gc := co.PrepareGoCache(context.Background(), base, true)
	if gc.ModCache == "" {
		t.Fatal("PrepareGoCache() returned empty ModCache")
	}
	b, err := os.ReadFile(dirsLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != maxGoModules {
		t.Fatalf("downloaded %d modules (%v), want cap of %d", len(lines), lines, maxGoModules)
	}
	all := string(b)
	for _, forbidden := range []string{"a/b/c/d", "vendor", "testdata", "node_modules", ".hidden", ".dot", "z/b/c"} {
		if strings.Contains(all, forbidden) {
			t.Errorf("forbidden module path %q was warmed:\n%s", forbidden, all)
		}
	}
	if !strings.Contains(all, "/a/b/c\n") {
		t.Errorf("depth-3 module a/b/c was not warmed:\n%s", all)
	}
	if !strings.HasSuffix(lines[0], "/repo") {
		t.Errorf("root module was not warmed first: %v", lines)
	}
}

func TestDiscoverGoModulesPrioritizesShallowestModules(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	files := map[string]string{
		"go.mod":     "module root\n",
		"a01/go.mod": "module a01\n",
		"a02/go.mod": "module a02\n",
		"a03/go.mod": "module a03\n",
		"a04/go.mod": "module a04\n",
		"a05/go.mod": "module a05\n",
		"a06/go.mod": "module a06\n",
		"a07/go.mod": "module a07\n",
		"a08/go.mod": "module a08\n",
		"a09/go.mod": "module a09\n",
		"b/c/go.mod": "module deep\n",
	}
	base := r.commit("1", files)
	head := r.commit("7", map[string]string{"README.md": "hi\n"})

	m := newGoCacheManager(t, r)
	co, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()

	modDirs, _, err := co.discoverGoModules(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	if len(modDirs) != maxGoModules {
		t.Fatalf("discoverGoModules returned %d dirs (%v), want %d", len(modDirs), modDirs, maxGoModules)
	}
	if modDirs[0] != "." {
		t.Errorf("modDirs[0] = %q, want root module \".\" prioritized ahead of submodules: %v", modDirs[0], modDirs)
	}
}

func TestReadGoCacheMetaRejectsTamperedFields(t *testing.T) {
	t.Parallel()
	validSHA := strings.Repeat("a", 40)
	validSHA256 := strings.Repeat("b", 64)
	validHash := "0123456789abcdef"

	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid sha1 and hash", `{"base_sha":"` + validSHA + `","mod_hash":"` + validHash + `","go_version":"go1.27.4","build_ok":true}`, true},
		{"valid sha256 and empty hash", `{"base_sha":"` + validSHA256 + `","mod_hash":"","go_version":"go1.27.4","build_ok":false}`, true},
		{"traversal mod_hash", `{"base_sha":"` + validSHA + `","mod_hash":"../../etc","go_version":"go1.27.4","build_ok":true}`, false},
		{"uppercase mod_hash", `{"base_sha":"` + validSHA + `","mod_hash":"0123456789ABCDEF","go_version":"go1.27.4","build_ok":true}`, false},
		{"short mod_hash", `{"base_sha":"` + validSHA + `","mod_hash":"0123456789abcde","go_version":"go1.27.4","build_ok":true}`, false},
		{"long mod_hash", `{"base_sha":"` + validSHA + `","mod_hash":"0123456789abcdef0","go_version":"go1.27.4","build_ok":true}`, false},
		{"empty base_sha", `{"base_sha":"","mod_hash":"` + validHash + `","go_version":"go1.27.4","build_ok":true}`, false},
		{"bad base_sha", `{"base_sha":"../../bad","mod_hash":"` + validHash + `","go_version":"go1.27.4","build_ok":true}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, goCacheMetaFile), []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			_, got := readGoCacheMeta(dir)
			if got != tc.ok {
				t.Errorf("readGoCacheMeta(%s) ok = %v, want %v", tc.raw, got, tc.ok)
			}
		})
	}
}

func TestPrepareGoCacheRejectsInvalidBaseSHAAndDegradesOnTimeout(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base := r.commit("1", map[string]string{"go.mod": "module ex\n", "a.go": "package ex\n"})
	head := r.commit("7", map[string]string{"a.go": "package ex\nvar a = 1\n"})

	started := filepath.Join(t.TempDir(), "started")
	m := newGoCacheManager(t, r)
	m.GoWarmTimeout = 1500 * time.Millisecond
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
touch `+started+`
sleep 15
`)

	co, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()

	if gc := co.PrepareGoCache(context.Background(), "--evil", true); gc.ModCache != "" || gc.BuildCache != "" {
		t.Errorf("invalid baseSHA = %+v, want empty", gc)
	}

	start := time.Now()
	gc := co.PrepareGoCache(context.Background(), base, true)
	if gc.ModCache != "" || gc.BuildCache != "" {
		t.Errorf("timed-out warm-up = %+v, want empty", gc)
	}
	if _, err := os.Stat(started); err != nil {
		t.Errorf("fake go never started before timeout: %v", err)
	}
	if time.Since(start) > 6*time.Second {
		t.Errorf("timed-out warm-up took %v, want bounded by GoWarmTimeout", time.Since(start))
	}
}
