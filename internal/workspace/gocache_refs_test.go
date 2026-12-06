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
