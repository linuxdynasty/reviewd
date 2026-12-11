package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWarmResetsAGoBuildCacheOverItsCap(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		limit int64
		kept  bool
	}{
		"under the cap": {limit: 1 << 20, kept: true},
		"over the cap":  {limit: 10},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRemote(t)
			base1 := r.commit("1", map[string]string{"go.mod": "module ex\n", "a.go": "package ex\n"})
			base2 := r.commit("2", map[string]string{"a.go": "package ex\nvar y = 1\n"})
			head := r.commit("7", map[string]string{"a.go": "package ex\nvar y = 2\n"})
			m := newGoCacheManager(t, r)
			m.maxGoBuildBytes = tc.limit
			m.Go = writeFakeGo(t, `
if [ "$1" = "env" ]; then echo "go1.27.4"; exit 0; fi
if [ "$1" = "build" ]; then mkdir -p "$GOCACHE/00"; printf 'bbbbbbbb' > "$GOCACHE/00/b"; fi
`)
			co, err := m.Checkout(context.Background(), "o/r", 7, head)
			if err != nil {
				t.Fatal(err)
			}
			defer co.Close()
			co.PrepareGoCache(context.Background(), base1, true)
			old := filepath.Join(m.goCacheDir("o/r"), "gocache", "old-entry")
			if err := os.WriteFile(old, []byte("stale-entry"), 0o600); err != nil {
				t.Fatal(err)
			}
			if gc := co.PrepareGoCache(context.Background(), base2, true); gc.BuildCache == "" {
				t.Fatalf("no build cache after warming base2: %+v", gc)
			}
			_, err = os.Stat(old)
			if kept := err == nil; kept != tc.kept {
				t.Errorf("old entry kept = %v, want %v", kept, tc.kept)
			}
		})
	}
}
