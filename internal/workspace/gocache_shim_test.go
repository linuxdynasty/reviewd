package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A version manager's go shim (mise, asdf) reads its settings from HOME and
// fails under the throwaway HOME that warm commands run with.
func TestPrepareGoCacheWorksThroughAHomeDependentGoShim(t *testing.T) {
	r := newRemote(t)
	base := r.commit("1", map[string]string{"go.mod": "module ex\n", "a.go": "package ex\n"})
	head := r.commit("7", map[string]string{"a.go": "package ex\nvar y = 2\n"})

	goroot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(goroot, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	real := `#!/bin/sh
if [ "$1 $2" = "env GOVERSION" ]; then echo go1.27.4; exit 0; fi
if [ "$1" = mod ]; then mkdir -p "$GOMODCACHE/pkg"; printf m > "$GOMODCACHE/pkg/x"; fi
if [ "$1" = build ]; then mkdir -p "$GOCACHE/00"; printf b > "$GOCACHE/00/b"; fi
`
	if err := os.WriteFile(filepath.Join(goroot, "bin", "go"), []byte(real), 0o755); err != nil {
		t.Fatal(err)
	}
	home, shims := t.TempDir(), t.TempDir()
	shim := "#!/bin/sh\nif [ \"$HOME\" != '" + home + "' ]; then echo 'config not trusted' >&2; exit 1; fi\n" +
		"if [ \"$1 $2\" = 'env GOROOT' ]; then echo '" + goroot + "'; exit 0; fi\nexit 1\n"
	if err := os.WriteFile(filepath.Join(shims, "go"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", shims+string(os.PathListSeparator)+os.Getenv("PATH"))

	m := newGoCacheManager(t, r)
	co, err := m.Checkout(context.Background(), "o/r", 7, head)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()
	if gc := co.PrepareGoCache(context.Background(), base, true); gc.ModCache == "" || gc.BuildCache == "" {
		t.Errorf("PrepareGoCache through a shim = %+v, want warm caches", gc)
	}

	// A toolchain upgrade moves the shim's target and removes the old one;
	// the daemon must follow without a restart.
	next := t.TempDir()
	if err := os.Rename(filepath.Join(goroot, "bin"), filepath.Join(next, "bin")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shims, "go"), []byte(strings.ReplaceAll(shim, goroot, next)), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := m.goBin(context.Background()), filepath.Join(next, "bin", "go"); got != want {
		t.Errorf("goBin after an upgrade = %q, want %q", got, want)
	}
}
