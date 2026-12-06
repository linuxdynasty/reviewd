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
  if grep -q broken a.go 2>/dev/null; then exit 1; fi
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
	m := newGoCacheManager(t, r)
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
}

func TestPrepareGoCacheRejectsInvalidBaseSHAAndDegradesOnTimeout(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base := r.commit("1", map[string]string{"go.mod": "module ex\n", "a.go": "package ex\n"})
	head := r.commit("7", map[string]string{"a.go": "package ex\nvar a = 1\n"})

	started := filepath.Join(t.TempDir(), "started")
	m := newGoCacheManager(t, r)
	m.GoWarmTimeout = 600 * time.Millisecond
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
touch `+started+`
sleep 10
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
	if time.Since(start) > 4*time.Second {
		t.Errorf("timed-out warm-up took %v, want bounded by GoWarmTimeout", time.Since(start))
	}
}
