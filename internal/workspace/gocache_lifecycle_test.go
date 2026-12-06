package workspace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrepareGoCacheAllowWarmFalseReusesExistingCacheWithoutRunningGo(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base1 := r.commit("1", map[string]string{"go.mod": "module ex\n", "a.go": "package ex\n"})
	base2 := r.commit("2", map[string]string{"a.go": "package ex\nvar y = 1\n"})
	head := r.commit("7", map[string]string{"a.go": "package ex\nvar y = 2\n"})

	// Cold repo with allowWarm=false must return empty with zero go invocations.
	called := filepath.Join(t.TempDir(), "called")
	mCold := newGoCacheManager(t, r)
	mCold.Go = writeFakeGo(t, "echo \"$*\" >> "+called+"\nexit 1")
	coCold, err := mCold.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer coCold.Close()
	if gc := coCold.PrepareGoCache(context.Background(), base1, false); gc.ModCache != "" || gc.BuildCache != "" {
		t.Errorf("cold allowWarm=false = %+v, want empty", gc)
	}
	if b, err := os.ReadFile(called); err == nil {
		t.Errorf("go ran on cold allowWarm=false:\n%s", b)
	}

	// Warm on base1, then reuse on untrusted base2 with allowWarm=false.
	m := newGoCacheManager(t, r)
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
if [ "$1" = "mod" ]; then mkdir -p "$GOMODCACHE/pkg"; printf 'm' > "$GOMODCACHE/pkg/x"; exit 0; fi
if [ "$1" = "build" ]; then mkdir -p "$GOCACHE/00"; printf 'b' > "$GOCACHE/00/b"; exit 0; fi
`)
	co1, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	gc1 := co1.PrepareGoCache(context.Background(), base1, true)
	co1.Close()

	// Replace go with a script that fails any mod/build command (only allows GOVERSION).
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
exit 99
`)
	co2, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co2.Close()
	gc2 := co2.PrepareGoCache(context.Background(), base2, false)
	if gc2.ModCache != gc1.ModCache || gc2.BuildCache == "" {
		t.Errorf("allowWarm=false on warm repo = %+v, want ModCache=%q and non-empty BuildCache", gc2, gc1.ModCache)
	}
}

func TestPrepareGoCacheBrokenBaseDoesNotReburnAndDegradesGracefully(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	brokenBase := r.commit("1", map[string]string{"go.mod": "module ex\n", "a.go": "package ex\nbroken\n"})
	fixedBase := r.commit("2", map[string]string{"a.go": "package ex\n"})
	head := r.commit("7", map[string]string{"a.go": "package ex\nvar ok = 1\n"})

	buildCalls := filepath.Join(t.TempDir(), "builds.log")
	m := newGoCacheManager(t, r)
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
if [ "$1" = "mod" ]; then mkdir -p "$GOMODCACHE/pkg"; printf 'm' > "$GOMODCACHE/pkg/x"; exit 0; fi
if [ "$1" = "build" ]; then
  echo "$*" >> `+buildCalls+`
  case "$(cat a.go 2>/dev/null)" in *broken*) exit 1 ;; esac
  mkdir -p "$GOCACHE/00"; printf 'b' > "$GOCACHE/00/b"
  exit 0
fi
`)

	co1, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	gc1 := co1.PrepareGoCache(context.Background(), brokenBase, true)
	co1.Close()
	if gc1.ModCache == "" || gc1.BuildCache != "" {
		t.Fatalf("broken base first try = %+v, want ModCache only", gc1)
	}

	// Second call for the same broken base must NOT retry go build.
	co2, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	gc2 := co2.PrepareGoCache(context.Background(), brokenBase, true)
	co2.Close()
	if gc2.ModCache != gc1.ModCache || gc2.BuildCache != "" {
		t.Fatalf("broken base second try = %+v, want same ModCache and empty BuildCache", gc2)
	}
	b, _ := os.ReadFile(buildCalls)
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); n != 1 {
		t.Errorf("go build ran %d times on broken base, want 1:\n%s", n, b)
	}

	// Fixed base warms cleanly.
	co3, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co3.Close()
	gc3 := co3.PrepareGoCache(context.Background(), fixedBase, true)
	if gc3.ModCache == "" || gc3.BuildCache == "" {
		t.Errorf("fixed base = %+v, want both ModCache and BuildCache", gc3)
	}
}

func TestPrepareGoCacheRefcountsAndRetiresOldModCacheOnClose(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base1 := r.commit("1", map[string]string{"go.mod": "module ex\n\ngo 1.22\n", "a.go": "package ex\n"})
	base2 := r.commit("2", map[string]string{"go.mod": "module ex\n\ngo 1.23\n", "a.go": "package ex\n"})
	head := r.commit("7", map[string]string{"a.go": "package ex\nvar z = 1\n"})

	m := newGoCacheManager(t, r)
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
if [ "$1" = "mod" ]; then mkdir -p "$GOMODCACHE/pkg"; printf 'm' > "$GOMODCACHE/pkg/x"; exit 0; fi
if [ "$1" = "build" ]; then mkdir -p "$GOCACHE/00"; printf 'b' > "$GOCACHE/00/b"; exit 0; fi
`)

	co1, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	gc1 := co1.PrepareGoCache(context.Background(), base1, true)
	if gc1.ModCache == "" {
		t.Fatal("co1 got empty ModCache")
	}

	// Keep co1 open while co2 warms base2 with a different go.mod hash.
	co2, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co2.Close()
	gc2 := co2.PrepareGoCache(context.Background(), base2, true)
	if gc2.ModCache == "" || gc2.ModCache == gc1.ModCache {
		t.Fatalf("co2 ModCache = %q, want a distinct dir from %q", gc2.ModCache, gc1.ModCache)
	}
	// Old gomod dir must remain alive while co1 still holds a reference.
	if _, err := os.Stat(gc1.ModCache); err != nil {
		t.Fatalf("retired ModCache %q disappeared while co1 was still open: %v", gc1.ModCache, err)
	}

	// Closing co1 drops the last reference and removes the retired dir.
	co1.Close()
	if _, err := os.Stat(gc1.ModCache); !os.IsNotExist(err) {
		t.Errorf("retired ModCache %q still exists after co1.Close(): %v", gc1.ModCache, err)
	}
	if _, err := os.Stat(gc2.ModCache); err != nil {
		t.Errorf("active ModCache %q was unexpectedly removed: %v", gc2.ModCache, err)
	}
}

func TestPrepareGoCacheDoesNotBlockConcurrentCheckoutOnSameRepo(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base := r.commit("1", map[string]string{"go.mod": "module ex\n", "a.go": "package ex\n"})
	head1 := r.commit("7", map[string]string{"a.go": "package ex\nvar v = 1\n"})
	head2 := r.commit("8", map[string]string{"a.go": "package ex\nvar v = 2\n"})

	tmp := t.TempDir()
	entered := filepath.Join(tmp, "entered")
	release := filepath.Join(tmp, "release")

	m := newGoCacheManager(t, r)
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
if [ "$1" = "mod" ]; then mkdir -p "$GOMODCACHE/pkg"; exit 0; fi
if [ "$1" = "build" ]; then
  touch `+entered+`
  while [ ! -f `+release+` ]; do sleep 0.02; done
  mkdir -p "$GOCACHE/00"; printf 'b' > "$GOCACHE/00/b"
  exit 0
fi
`)

	co1, err := m.Checkout(context.Background(), "o/r", 7, head1)
	if err != nil {
		t.Fatal(err)
	}
	defer co1.Close()

	done := make(chan GoCache, 1)
	go func() {
		done <- co1.PrepareGoCache(context.Background(), base, true)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(entered); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for fake go build to start")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Another Checkout on the same repo must not block on the in-progress warm-up.
	ctx2, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	co2, err := m.Checkout(ctx2, "o/r", 8, head2)
	if err != nil {
		_ = os.WriteFile(release, []byte("go"), 0o600)
		t.Fatalf("concurrent Checkout blocked or failed during warm-up: %v", err)
	}
	co2.Close()

	if err := os.WriteFile(release, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	gc := <-done
	if gc.ModCache == "" || gc.BuildCache == "" {
		t.Errorf("PrepareGoCache() after release = %+v, want populated", gc)
	}
}

func TestSweepCleansGoCacheStagingAndUnreferencedModDirs(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base := r.commit("1", map[string]string{"go.mod": "module ex\n", "a.go": "package ex\n"})
	head := r.commit("7", map[string]string{"a.go": "package ex\nvar x = 1\n"})
	m := newGoCacheManager(t, r)

	// Populate the bare repo so we can attach a real crashed warm-*/repo worktree.
	co, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	co.Close()

	cacheDir := filepath.Join(m.Root, "cache", "go", "o", "r")
	activeMod := filepath.Join(cacheDir, "gomod-0123456789abcdef")
	staleMod := filepath.Join(cacheDir, "gomod-deadbeefdeadbeef")
	tmpMod := filepath.Join(cacheDir, "gomod-tmp-crash")
	warmDir := filepath.Join(cacheDir, "warm-crash")
	goCache := filepath.Join(cacheDir, "gocache")

	for _, d := range []string{activeMod, staleMod, tmpMod, warmDir, goCache} {
		if err := os.MkdirAll(filepath.Join(d, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "sub", "f"), []byte("x"), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	bare := m.bareDir("o/r")
	warmRepo := filepath.Join(warmDir, "repo")
	if _, err := m.run(context.Background(), bare, "worktree", "add", "--detach", "-q", warmRepo, base); err != nil {
		t.Fatalf("worktree add crashed warm repo: %v", err)
	}
	wtDir := filepath.Join(bare, "worktrees")
	if entries, err := os.ReadDir(wtDir); err != nil || len(entries) == 0 {
		t.Fatalf("expected crashed worktree admin entry under %s before Sweep, got %v, %v", wtDir, entries, err)
	}

	// Make staleMod read-only like a real GOMODCACHE snapshot.
	if err := chmodTreeReadOnly(staleMod); err != nil {
		t.Fatal(err)
	}
	metaBytes, _ := json.Marshal(goCacheMeta{
		BaseSHA:   strings.Repeat("a", 40),
		ModHash:   "0123456789abcdef",
		GoVersion: "go1.27.4",
		BuildOK:   true,
	})
	if err := os.WriteFile(filepath.Join(cacheDir, goCacheMetaFile), metaBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := m.Sweep(); err != nil {
		t.Fatalf("Sweep() error = %v", err)
	}
	for _, gone := range []string{staleMod, tmpMod, warmDir} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%q survived Sweep(): %v", gone, err)
		}
	}
	for _, kept := range []string{activeMod, goCache, filepath.Join(cacheDir, goCacheMetaFile)} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("active cache artifact %q was deleted by Sweep(): %v", kept, err)
		}
	}
	if entries, err := os.ReadDir(wtDir); err == nil && len(entries) != 0 {
		t.Errorf("crashed warm worktree admin records survived Sweep() under %s: %d entries", wtDir, len(entries))
	}
}

func TestPrepareGoCacheBaseRevertKeepsReusedModCacheAlive(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base1 := r.commit("1", map[string]string{"go.mod": "module ex\n\ngo 1.22\n", "a.go": "package ex\n"})
	base2 := r.commit("2", map[string]string{"go.mod": "module ex\n\ngo 1.23\n", "a.go": "package ex\n"})
	base3 := r.commit("3", map[string]string{"go.mod": "module ex\n\ngo 1.22\n", "a.go": "package ex\nvar rev = 1\n"})
	head := r.commit("7", map[string]string{"a.go": "package ex\nvar pr = 1\n"})

	tmp := t.TempDir()
	blockBuild := filepath.Join(tmp, "block")
	inBuild := filepath.Join(tmp, "in-build")
	resumeBuild := filepath.Join(tmp, "resume")

	m := newGoCacheManager(t, r)
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
if [ "$1" = "mod" ]; then mkdir -p "$GOMODCACHE/pkg"; printf 'm' > "$GOMODCACHE/pkg/x"; exit 0; fi
if [ "$1" = "build" ] && [ "$2" = "-race" ]; then exit 0; fi
if [ "$1" = "build" ]; then
  if [ -f `+blockBuild+` ]; then
    touch `+inBuild+`
    while [ ! -f `+resumeBuild+` ]; do sleep 0.02; done
  fi
  if [ ! -f "$GOMODCACHE/pkg/x" ]; then echo "missing gomodcache" >&2; exit 1; fi
  mkdir -p "$GOCACHE/00"; printf 'b' > "$GOCACHE/00/b"
  exit 0
fi
`)

	co1, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	gc1 := co1.PrepareGoCache(context.Background(), base1, true)
	if gc1.ModCache == "" {
		t.Fatal("co1 got empty ModCache")
	}

	// Warm base2 (modHash B) while co1 still holds modHash A, then close co2.
	co2, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	gc2 := co2.PrepareGoCache(context.Background(), base2, true)
	if gc2.ModCache == "" || gc2.ModCache == gc1.ModCache {
		t.Fatalf("co2 ModCache = %q, want distinct from %q", gc2.ModCache, gc1.ModCache)
	}
	co2.Close()

	// Revert to base3 (modHash A) while co1 is still open, and close co1 mid-build.
	if err := os.WriteFile(blockBuild, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	co3, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan GoCache, 1)
	go func() {
		done <- co3.PrepareGoCache(context.Background(), base3, true)
	}()

	waitForFile(t, inBuild, 5*time.Second)
	co1.Close()
	if err := os.WriteFile(resumeBuild, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}

	gc3 := <-done
	if gc3.ModCache != gc1.ModCache || gc3.BuildCache == "" {
		t.Fatalf("co3 after revert = %+v, want ModCache=%q and non-empty BuildCache", gc3, gc1.ModCache)
	}
	if _, err := os.Stat(filepath.Join(gc1.ModCache, "pkg", "x")); err != nil {
		t.Errorf("reused ModCache %q lost contents during/after revert: %v", gc1.ModCache, err)
	}
	if _, err := os.Stat(gc2.ModCache); !os.IsNotExist(err) {
		t.Errorf("superseded ModCache B %q was not retired and cleaned after revert: %v", gc2.ModCache, err)
	}

	co3.Close()
	if _, err := os.Stat(filepath.Join(gc1.ModCache, "pkg", "x")); err != nil {
		t.Errorf("active ModCache A %q was deleted after co1 and co3 closed: %v", gc1.ModCache, err)
	}
}

func TestPrepareGoCacheCancelledWarmDoesNotRetireActiveModCache(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base1 := r.commit("1", map[string]string{"go.mod": "module ex\n\ngo 1.22\n", "a.go": "package ex\n"})
	base2 := r.commit("2", map[string]string{"go.mod": "module ex\n\ngo 1.23\n", "a.go": "package ex\n"})
	head := r.commit("7", map[string]string{"a.go": "package ex\nvar pr = 1\n"})

	tmp := t.TempDir()
	blockBuild := filepath.Join(tmp, "block")
	inBuild := filepath.Join(tmp, "in-build")

	m := newGoCacheManager(t, r)
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
if [ "$1" = "mod" ]; then mkdir -p "$GOMODCACHE/pkg"; printf 'm' > "$GOMODCACHE/pkg/x"; exit 0; fi
if [ "$1" = "build" ] && [ "$2" = "-race" ]; then exit 0; fi
if [ "$1" = "build" ]; then
  if [ -f `+blockBuild+` ]; then
    touch `+inBuild+`
    sleep 30
  fi
  mkdir -p "$GOCACHE/00"; printf 'b' > "$GOCACHE/00/b"
  exit 0
fi
`)

	co1, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	gc1 := co1.PrepareGoCache(context.Background(), base1, true)
	if gc1.ModCache == "" {
		t.Fatal("co1 got empty ModCache")
	}

	if err := os.WriteFile(blockBuild, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	co2, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	done := make(chan GoCache, 1)
	go func() {
		done <- co2.PrepareGoCache(ctx2, base2, true)
	}()

	waitForFile(t, inBuild, 5*time.Second)
	cancel2()
	if gc2 := <-done; gc2.ModCache != "" || gc2.BuildCache != "" {
		t.Errorf("cancelled PrepareGoCache() = %+v, want empty", gc2)
	}
	co2.Close()

	cacheDir := m.goCacheDir("o/r")
	meta, ok := readGoCacheMeta(cacheDir)
	if !ok || meta.BaseSHA != base1 || filepath.Join(cacheDir, "gomod-"+meta.ModHash) != gc1.ModCache {
		t.Fatalf("meta.json after cancelled warm = %+v (ok=%v), want base1 and %q", meta, ok, gc1.ModCache)
	}

	// Closing co1 must NOT delete gomod-A because meta.json still points to it.
	co1.Close()
	if _, err := os.Stat(filepath.Join(gc1.ModCache, "pkg", "x")); err != nil {
		t.Errorf("active ModCache A %q was deleted by co1.Close() after cancelled warm of B: %v", gc1.ModCache, err)
	}
}

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
