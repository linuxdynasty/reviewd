package findings

import (
	"reflect"
	"strings"
	"testing"
)

// sampleDiff uses {TAB} for the trailing tab git adds after paths with spaces,
// so the source file itself carries no trailing whitespace.
var sampleDiff = strings.ReplaceAll(`diff --git a/a.go b/a.go
index 111..222 100644
--- a/a.go
+++ b/a.go
@@ -1,3 +1,4 @@
 package a
-var old = 1
+var added = 2
+var also = 3
 func keep() {}
@@ -20,2 +21,3 @@ func other() {
 ctx
+tail
 end
diff --git a/new.txt b/new.txt
new file mode 100644
--- /dev/null
+++ b/new.txt
@@ -0,0 +1,2 @@
+one
+two
diff --git a/gone.go b/gone.go
deleted file mode 100644
--- a/gone.go
+++ /dev/null
@@ -1,2 +0,0 @@
-x
-y
diff --git a/old name.go b/new name.go
similarity index 90%
rename from old name.go
rename to new name.go
--- a/old name.go
+++ b/new name.go{TAB}
@@ -5,1 +5,2 @@
 keep
+renamed line
diff --git a/img.png b/img.png
Binary files a/img.png and b/img.png differ
`, "{TAB}", "\t")

func TestParseDiffIndexesNewSideLines(t *testing.T) {
	idx := ParseDiff(sampleDiff)

	for _, tc := range []struct {
		file string
		line int
		want bool
	}{
		{"a.go", 1, true},   // context
		{"a.go", 2, true},   // added
		{"a.go", 3, true},   // added
		{"a.go", 4, true},   // context after the added lines
		{"a.go", 5, false},  // outside any hunk
		{"a.go", 21, true},  // second hunk starts at 21
		{"a.go", 22, true},  // added
		{"a.go", 23, true},  // context
		{"a.go", 24, false}, // past the hunk
		{"new.txt", 1, true},
		{"new.txt", 2, true},
		{"new.txt", 3, false},
		{"new name.go", 6, true}, // rename: the new name, new-side line
		{"old name.go", 6, false},
		{"gone.go", 1, false}, // deleted files have no new side
		{"img.png", 1, false}, // binary files have no lines
		{"missing.go", 1, false},
	} {
		if got := idx.Has(tc.file, tc.line); got != tc.want {
			t.Errorf("Has(%q, %d) = %v, want %v", tc.file, tc.line, got, tc.want)
		}
	}
}

func TestParseDiffEmptyAndGarbage(t *testing.T) {
	for _, in := range []string{"", "not a diff\nat all\n", "@@ -1 +1 @@\n+orphan hunk with no file\n"} {
		idx := ParseDiff(in)
		if idx.Has("a.go", 1) {
			t.Errorf("ParseDiff(%q).Has = true, want false", in)
		}
	}
}

func TestParseDiffIgnoresNoNewlineMarker(t *testing.T) {
	idx := ParseDiff("--- a/x\n+++ b/x\n@@ -1 +1,2 @@\n a\n+b\n\\ No newline at end of file\n")
	if !idx.Has("x", 1) || !idx.Has("x", 2) || idx.Has("x", 3) {
		t.Errorf("marker line shifted the line numbers: %v", idx)
	}
}

func TestParseDiffSkipsNoNewlineMarkerInsideAHunk(t *testing.T) {
	// A marker follows the removed line, and the hunk goes on to end with an
	// added line that reads "+++ b/other". Counting the marker as a line of the
	// hunk indexes the same numbers here but ends the hunk one line early, so
	// that last line reads as a file header and the next hunk is indexed under
	// "other". git writes no hunk after such a marker, so this diff is built by
	// hand: without the second hunk the mistake cannot be seen in the index.
	got := ParseDiff("--- a/x\n+++ b/x\n@@ -1 +1,2 @@\n-a\n\\ No newline at end of file\n+b\n+++ b/other\n@@ -10 +11 @@\n c\n")
	want := DiffIndex{"x": {1: true, 2: true, 11: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseDiff = %v, want %v", got, want)
	}
}

func TestParseDiffUnquotesGitQuotedPaths(t *testing.T) {
	diff := "diff --git \"a/caf\\303\\251.go\" \"b/caf\\303\\251.go\"\n--- \"a/caf\\303\\251.go\"\n+++ \"b/caf\\303\\251.go\"\n@@ -1 +1,2 @@\n a\n+b\n" +
		"diff --git \"a/q\\\"uote\\tname.go\" \"b/q\\\"uote\\tname.go\"\n--- a/x\n+++ \"b/q\\\"uote\\tname.go\"\n@@ -1 +1,2 @@\n a\n+b\n"
	idx := ParseDiff(diff)
	if !idx.Has("café.go", 2) {
		t.Errorf("octal-escaped UTF-8 name was not decoded; index keys: %v", idx)
	}
	if !idx.Has("q\"uote\tname.go", 2) {
		t.Errorf("escaped quote and tab were not decoded; index keys: %v", idx)
	}
}
