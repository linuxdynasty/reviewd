package packet

import (
	"net/http"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/findings"
	"github.com/linuxdynasty/reviewd/internal/github"
)

// tooLarge is a source whose diff GitHub refuses to serve, so Build rebuilds it
// from the per-file patches.
func tooLarge(files ...github.File) *fakeSource {
	src := baseSource()
	src.diff, src.diffErr = "", &github.APIError{Status: http.StatusNotAcceptable, Message: "diff too large"}
	src.files = files
	return src
}

// Git allows a newline in a path. Written raw into a rebuilt header, the rest
// of the name is a header and a hunk of its own that swallows later files.
func TestRebuiltDiffHeadersCannotBeForgedByAFileName(t *testing.T) {
	hostile := "a\n+++ b/z.md\n@@ -0,0 +1,100000 @@\n.txt"
	p, dir := build(t, tooLarge(
		github.File{Filename: hostile, Status: "added", Patch: "@@ -0,0 +1 @@\n+x"},
		github.File{Filename: "later.go", Status: "added", Patch: "@@ -0,0 +1 @@\n+time.Sleep(1)"},
	))

	if got := read(t, dir, "escape-hatches.md"); !strings.Contains(got, "- later.go:1: time.Sleep(1)") {
		t.Errorf("the file after the hostile name was not scanned:\n%s", got)
	}
	idx := findings.ParseDiff(p.Diff)
	if !idx.Has(hostile, 1) || !idx.Has("later.go", 1) || len(idx) != 2 {
		t.Errorf("index = %v, want exactly line 1 of the hostile name and of later.go\n%s", idx, p.Diff)
	}
}

// The trailer names the files GitHub gave no patch for. A raw name there can
// forge added lines in a file the change never touched.
func TestRebuiltDiffTrailerCannotBeForgedByAFileName(t *testing.T) {
	hostile := "x\n+++ b/main.go\n@@ -0,0 +700 @@\n+time.Sleep(1) //nolint"
	p, dir := build(t, tooLarge(
		github.File{Filename: "a.go", Status: "modified", Patch: "@@ -1 +1,2 @@\n a\n+b"},
		github.File{Filename: hostile, Status: "modified"},
	))

	if got := read(t, dir, "escape-hatches.md"); strings.Contains(got, "main.go:700") || p.EscapeHatches != 0 {
		t.Errorf("a file name forged an entry (count %d):\n%s", p.EscapeHatches, got)
	}
	idx := findings.ParseDiff(p.Diff)
	if idx.Has("main.go", 700) || len(idx) != 1 {
		t.Errorf("index = %v, want only a.go\n%s", idx, p.Diff)
	}
	if want := `: "x\n+++ b/main.go\n@@ -0,0 +700 @@\n+time.Sleep(1) //nolint"]`; !strings.Contains(p.Diff, want) {
		t.Errorf("the omitted file is not named in its quoted form %s:\n%s", want, p.Diff)
	}
}
