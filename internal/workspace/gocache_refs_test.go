package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckoutCloseReleasesRepoLockBeforeRemovingRetiredGoMod(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base1 := r.commit("1", map[string]string{"go.mod": "module ex\n\ngo 1.22\n", "a.go": "package ex\n"})
	base2 := r.commit("2", map[string]string{"go.mod": "module ex\n\ngo 1.23\n", "a.go": "package ex\n"})
	head1 := r.commit("7", map[string]string{"a.go": "package ex\nvar p = 1\n"})
	head2 := r.commit("8", map[string]string{"a.go": "package ex\nvar p = 2\n"})

	m := newGoCacheManager(t, r)
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
if [ "$1" = "mod" ]; then mkdir -p "$GOMODCACHE/pkg"; printf 'm' > "$GOMODCACHE/pkg/x"; exit 0; fi
if [ "$1" = "build" ]; then mkdir -p "$GOCACHE/00"; printf 'b' > "$GOCACHE/00/b"; exit 0; fi
`)

	co1, err := m.Checkout(context.Background(), "o/r", 7, head1)
	if err != nil {
		t.Fatal(err)
	}
	gc1 := co1.PrepareGoCache(context.Background(), base1, true)
	if gc1.ModCache == "" {
		t.Fatal("co1 got empty ModCache")
	}

	co2, err := m.Checkout(context.Background(), "o/r", 7, head1)
	if err != nil {
		t.Fatal(err)
	}
	defer co2.Close()
	if gc2 := co2.PrepareGoCache(context.Background(), base2, true); gc2.ModCache == "" || gc2.ModCache == gc1.ModCache {
		t.Fatalf("co2 ModCache = %q, want distinct from %q", gc2.ModCache, gc1.ModCache)
	}

	removing := make(chan struct{}, 1)
	release := make(chan struct{})
	m.removeAll = func(p string) error {
		if strings.HasPrefix(filepath.Base(p), "gomod-") {
			select {
			case removing <- struct{}{}:
			default:
			}
			<-release
		}
		return removeTree(p)
	}

	closed := make(chan struct{})
	go func() {
		co1.Close()
		close(closed)
	}()

	select {
	case <-removing:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("timed out waiting for co1.Close() to start removing retired GOMODCACHE")
	}

	type checkoutRes struct {
		co  *Checkout
		err error
	}
	resCh := make(chan checkoutRes, 1)
	go func() {
		co, err := m.Checkout(context.Background(), "o/r", 8, head2)
		resCh <- checkoutRes{co: co, err: err}
	}()

	var res checkoutRes
	select {
	case res = <-resCh:
		close(release)
		<-closed
	case <-time.After(3 * time.Second):
		close(release)
		<-closed
		res = <-resCh
		if res.co != nil {
			res.co.Close()
		}
		t.Fatal("concurrent Checkout blocked while Close removed retired GOMODCACHE")
	}
	if res.err != nil {
		t.Fatalf("concurrent Checkout failed: %v", res.err)
	}
	res.co.Close()
}

func TestRetireAtomicRenameDoesNotDeleteRebuiltModCache(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base1 := r.commit("1", map[string]string{"go.mod": "module ex\n\ngo 1.22\n", "a.go": "package ex\n"})
	base2 := r.commit("2", map[string]string{"go.mod": "module ex\n\ngo 1.23\n", "a.go": "package ex\n"})
	base3 := r.commit("3", map[string]string{"go.mod": "module ex\n\ngo 1.22\n", "a.go": "package ex\nvar r = 1\n"})
	head := r.commit("7", map[string]string{"a.go": "package ex\nvar p = 1\n"})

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

	co2, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	gc2 := co2.PrepareGoCache(context.Background(), base2, true)
	if gc2.ModCache == "" || gc2.ModCache == gc1.ModCache {
		t.Fatalf("co2 ModCache = %q, want distinct from %q", gc2.ModCache, gc1.ModCache)
	}
	co2.Close()

	// Pause co1's unlocked remove of the retired gomod snapshot while co3 rebuilds base3 (modHash A).
	removedCh := make(chan string, 1)
	release := make(chan struct{})
	var paused atomic.Bool
	m.removeAll = func(p string) error {
		if strings.HasPrefix(filepath.Base(p), "gomod-") && paused.CompareAndSwap(false, true) {
			removedCh <- p
			<-release
		}
		return removeTree(p)
	}

	closed := make(chan struct{})
	go func() {
		co1.Close()
		close(closed)
	}()

	var removedPath string
	select {
	case removedPath = <-removedCh:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("timed out waiting for co1.Close() to remove retired gomod")
	}

	if !strings.HasPrefix(filepath.Base(removedPath), "gomod-tmp-retire-") {
		close(release)
		<-closed
		t.Fatalf("unlocked remove targeted %q instead of a gomod-tmp-retire-* path", removedPath)
	}
	if _, err := os.Stat(gc1.ModCache); !os.IsNotExist(err) {
		close(release)
		<-closed
		t.Fatalf("original ModCache %q still exists after atomic retire rename: %v", gc1.ModCache, err)
	}

	co3, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		close(release)
		<-closed
		t.Fatal(err)
	}
	gc3 := co3.PrepareGoCache(context.Background(), base3, true)
	close(release)
	<-closed

	if gc3.ModCache != gc1.ModCache || gc3.BuildCache == "" {
		co3.Close()
		t.Fatalf("rebuilt co3 = %+v, want ModCache=%q and non-empty BuildCache", gc3, gc1.ModCache)
	}
	if _, err := os.Stat(filepath.Join(gc3.ModCache, "pkg", "x")); err != nil {
		co3.Close()
		t.Fatalf("rebuilt ModCache %q was clobbered by delayed remove of %q: %v", gc3.ModCache, removedPath, err)
	}
	if _, err := os.Stat(removedPath); !os.IsNotExist(err) {
		co3.Close()
		t.Errorf("staged retired dir %q was not removed: %v", removedPath, err)
	}
	co3.Close()
}

func TestPrepareGoCacheUntrustedBaseSkipsMismatchedModCache(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base1 := r.commit("1", map[string]string{
		"go.mod": "module ex\n\ngo 1.22\n",
		"a.go":   "package ex\n",
	})
	base2 := r.commit("2", map[string]string{
		"go.mod": "module ex\n\ngo 1.23\n\nrequire example.com/dep v1.0.0\n",
		"a.go":   "package ex\nvar y = 1\n",
	})
	base3 := r.commit("3", map[string]string{
		"go.mod": "module ex\n\ngo 1.22\n",
		"a.go":   "package ex\nvar y = 2\n",
	})
	git(t, r.dir, "rm", "-q", "go.mod")
	baseNoGo := r.commit("4", map[string]string{"README.md": "no go here\n"})
	head := r.commit("7", map[string]string{"README.md": "pr\n"})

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
	if gc1.ModCache == "" || gc1.BuildCache == "" {
		t.Fatalf("warm base1 = %+v, want both ModCache and BuildCache", gc1)
	}

	// Replace go with a script that only allows GOVERSION and logs any mod/build call.
	badCalls := filepath.Join(t.TempDir(), "bad-go-calls")
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
echo "$*" >> `+badCalls+`
exit 99
`)

	// Untrusted base2 with a different go.mod must NOT mount the mismatched read-only ModCache.
	co2, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co2.Close()
	gc2 := co2.PrepareGoCache(context.Background(), base2, false)
	if gc2.ModCache != "" {
		t.Errorf("untrusted base2 (mismatched go.mod) mounted ModCache=%q, want empty", gc2.ModCache)
	}
	if gc2.BuildCache == "" {
		t.Errorf("untrusted base2 BuildCache is empty, want CoW build cache clone")
	}

	// Untrusted baseNoGo without go.mod must also skip ModCache.
	coNoGo, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer coNoGo.Close()
	if gcNoGo := coNoGo.PrepareGoCache(context.Background(), baseNoGo, false); gcNoGo.ModCache != "" {
		t.Errorf("untrusted baseNoGo mounted ModCache=%q, want empty", gcNoGo.ModCache)
	}

	// Untrusted base3 with the same go.mod hash as base1 must still reuse ModCache.
	co3, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co3.Close()
	gc3 := co3.PrepareGoCache(context.Background(), base3, false)
	if gc3.ModCache != gc1.ModCache || gc3.BuildCache == "" {
		t.Errorf("untrusted base3 (matching go.mod) = %+v, want ModCache=%q and non-empty BuildCache", gc3, gc1.ModCache)
	}

	if b, err := os.ReadFile(badCalls); err == nil {
		t.Errorf("allowWarm=false ran non-GOVERSION go commands:\n%s", b)
	}
}

func TestPrepareGoCacheClearsStaleMetaWhenGoModuleRemoved(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base1 := r.commit("1", map[string]string{"go.mod": "module ex\n", "a.go": "package ex\n"})
	git(t, r.dir, "rm", "-q", "go.mod")
	base2 := r.commit("2", map[string]string{"README.md": "no longer Go\n"})
	head := r.commit("7", map[string]string{"README.md": "pr\n"})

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
	if gc1.ModCache == "" {
		t.Fatal("warm base1 got empty ModCache")
	}

	// Warming non-Go base2 must clear stale meta.json and retire the old gomod snapshot.
	co2, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	gc2 := co2.PrepareGoCache(context.Background(), base2, true)
	co2.Close()
	if gc2.ModCache != "" || gc2.BuildCache != "" {
		t.Fatalf("base2 after go.mod removal = %+v, want empty", gc2)
	}
	cacheDir := m.goCacheDir("o/r")
	if _, err := os.Stat(filepath.Join(cacheDir, goCacheMetaFile)); !os.IsNotExist(err) {
		t.Errorf("stale meta.json survived after go.mod removal: %v", err)
	}
	if _, err := os.Stat(gc1.ModCache); !os.IsNotExist(err) {
		t.Errorf("stale ModCache %q survived after go.mod removal: %v", gc1.ModCache, err)
	}

	// Subsequent calls on base2 must make zero go invocations.
	called := filepath.Join(t.TempDir(), "go-called")
	m.Go = writeFakeGo(t, "echo \"$*\" >> "+called+"\nexit 1")
	co3, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co3.Close()
	if gc := co3.PrepareGoCache(context.Background(), base2, true); gc.ModCache != "" || gc.BuildCache != "" {
		t.Errorf("subsequent allowWarm=true on non-Go base2 = %+v, want empty", gc)
	}
	if gc := co3.PrepareGoCache(context.Background(), base2, false); gc.ModCache != "" || gc.BuildCache != "" {
		t.Errorf("subsequent allowWarm=false on non-Go base2 = %+v, want empty", gc)
	}
	if b, err := os.ReadFile(called); err == nil {
		t.Errorf("go was invoked after stale meta cleanup:\n%s", b)
	}
}

func TestPrepareGoCacheFailedModDownloadDoesNotRecordStaleModHash(t *testing.T) {
	t.Parallel()
	r := newRemote(t)
	base1 := r.commit("1", map[string]string{"go.mod": "module ex\n\ngo 1.27\n", "a.go": "package ex\n"})
	base2 := r.commit("2", map[string]string{"go.mod": "module ex\n\ngo 1.27\n\nrequire example.com/newdep v1.0.0\n", "a.go": "package ex\n"})
	head := r.commit("7", map[string]string{"a.go": "package ex\n// pr\n"})

	m := newGoCacheManager(t, r)
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
if [ "$1" = "mod" ]; then mkdir -p "$GOMODCACHE/pkg"; printf 'm1' > "$GOMODCACHE/pkg/x"; exit 0; fi
if [ "$1" = "build" ]; then mkdir -p "$GOCACHE/00"; printf 'b1' > "$GOCACHE/00/b"; exit 0; fi
`)
	co1, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	gc1 := co1.PrepareGoCache(context.Background(), base1, true)
	co1.Close()
	if gc1.ModCache == "" {
		t.Fatal("warm base1 got empty ModCache")
	}

	// Simulate go mod download failing for base2 (whose go.mod differs from base1).
	m.Go = writeFakeGo(t, `
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then echo "go1.27.4"; exit 0; fi
if [ "$1" = "mod" ]; then echo "network down" >&2; exit 1; fi
exit 1
`)
	co2, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	gc2 := co2.PrepareGoCache(context.Background(), base2, true)
	co2.Close()
	if gc2.ModCache != "" || gc2.BuildCache != "" {
		t.Errorf("failed mod download for base2 returned %+v, want empty GoCache", gc2)
	}

	meta, ok := readGoCacheMeta(m.goCacheDir("o/r"))
	if !ok {
		t.Fatal("expected meta.json after failed base2 warm")
	}
	if meta.BaseSHA != base2 || meta.ModHash != "" || meta.BuildOK {
		t.Errorf("meta after failed base2 mod download = %+v, want BaseSHA=%s ModHash=\"\" BuildOK=false", meta, base2)
	}

	// A follow-up trusted review on base2 must also stay cold rather than mounting base1's GOMODCACHE.
	co3, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co3.Close()
	if gc3 := co3.PrepareGoCache(context.Background(), base2, true); gc3.ModCache != "" || gc3.BuildCache != "" {
		t.Errorf("follow-up base2 returned %+v, want empty GoCache", gc3)
	}
}
