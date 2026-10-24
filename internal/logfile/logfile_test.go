package logfile

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestWritesAppendToTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "reviewd.log")
	w, err := Open(path, 1024, 3)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer w.Close()
	_, _ = w.Write([]byte("one\n"))
	_, _ = w.Write([]byte("two\n"))
	b, _ := os.ReadFile(path)
	if string(b) != "one\ntwo\n" {
		t.Errorf("file = %q", b)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600: logs name repos and PR titles", info.Mode().Perm())
	}
}

func TestRotatesWhenTheFileWouldPassTheLimitAndKeepsOnlyN(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "reviewd.log")
	w, err := Open(path, 100, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	line := strings.Repeat("x", 59) + "\n" // 60 bytes: two lines pass the 100 byte limit
	for i := 0; i < 7; i++ {
		if _, err := w.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	got := names(t, dir)
	want := []string{"reviewd.log", "reviewd.log.1", "reviewd.log.2"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("files = %v, want %v: the oldest must be deleted", got, want)
	}
	for _, f := range want {
		info, _ := os.Stat(filepath.Join(dir, f))
		if info.Size() > 100 {
			t.Errorf("%s is %d bytes, over the 100 byte limit", f, info.Size())
		}
	}
}

func TestNoLineIsSplitAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	w, _ := Open(filepath.Join(dir, "r.log"), 50, 5)
	defer w.Close()
	for i := 0; i < 20; i++ {
		_, _ = w.Write([]byte(strings.Repeat("y", 29) + "\n"))
	}
	for _, f := range names(t, dir) {
		b, _ := os.ReadFile(filepath.Join(dir, f))
		for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
			if l != "" && len(l) != 29 {
				t.Errorf("%s has a split line of length %d", f, len(l))
			}
		}
	}
}

func TestReopenedFileKeepsAppendingAndCountsExistingBytes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "r.log")
	w, _ := Open(path, 100, 2)
	_, _ = w.Write([]byte(strings.Repeat("a", 79) + "\n"))
	w.Close()
	w, _ = Open(path, 100, 2)
	defer w.Close()
	_, _ = w.Write([]byte(strings.Repeat("b", 39) + "\n")) // 80 + 40 > 100, so this rotates
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Errorf("no rotation after reopening a nearly full file: %v", err)
	}
}

func TestConcurrentWritesAreSafe(t *testing.T) {
	dir := t.TempDir()
	w, _ := Open(filepath.Join(dir, "r.log"), 500, 3)
	defer w.Close()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_, _ = w.Write([]byte(strings.Repeat("z", 19) + "\n"))
			}
		}()
	}
	wg.Wait()
}

func TestKeepZeroDiscardsRotatedLogs(t *testing.T) {
	dir := t.TempDir()
	w, _ := Open(filepath.Join(dir, "r.log"), 50, 0)
	defer w.Close()
	for i := 0; i < 10; i++ {
		if _, err := w.Write([]byte(strings.Repeat("k", 29) + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if got := names(t, dir); len(got) != 1 || got[0] != "r.log" {
		t.Errorf("files = %v, want only the live log", got)
	}
}
