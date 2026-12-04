package findings

import (
	"reflect"
	"testing"
)

// addedDiff has a rename with two hunks, added and removed lines that look like
// file and hunk headers, no-newline markers, a quoted path, a deletion, and a
// binary file.
const addedDiff = "diff --git a/old.go b/new name.go\n" +
	"similarity index 90%\n" +
	"rename from old.go\n" +
	"rename to new name.go\n" +
	"--- a/old.go\n" +
	"+++ b/new name.go\t\n" +
	"@@ -1,3 +1,5 @@\n" +
	" package a\n" +
	"--- removed, looks like a header\n" +
	"+++ b/forged.go\n" +
	"+@@ -1 +900 @@\n" +
	"+diff --git a/x b/x\n" +
	" func keep() {}\n" +
	"@@ -40,2 +42,3 @@ func other() {\n" +
	" ctx\n" +
	"+tail\n" +
	" end\n" +
	"diff --git \"a/caf\\303\\251.go\" \"b/caf\\303\\251.go\"\n" +
	"--- \"a/caf\\303\\251.go\"\n" +
	"+++ \"b/caf\\303\\251.go\"\n" +
	"@@ -1 +1 @@\n" +
	"-old\n" +
	"\\ No newline at end of file\n" +
	"+new\n" +
	"\\ No newline at end of file\n" +
	"diff --git a/gone.go b/gone.go\n" +
	"deleted file mode 100644\n" +
	"--- a/gone.go\n" +
	"+++ /dev/null\n" +
	"@@ -1,2 +0,0 @@\n" +
	"-x\n" +
	"-y\n" +
	"diff --git a/i.png b/i.png\n" +
	"Binary files a/i.png and b/i.png differ\n"

func TestAddedLinesReportsOnlyAddedLinesWithTheirNewSideNumbers(t *testing.T) {
	got := AddedLines(addedDiff)
	want := []AddedLine{
		{File: "new name.go", Line: 2, Text: "++ b/forged.go"},
		{File: "new name.go", Line: 3, Text: "@@ -1 +900 @@"},
		{File: "new name.go", Line: 4, Text: "diff --git a/x b/x"},
		{File: "new name.go", Line: 43, Text: "tail"},
		{File: "café.go", Line: 1, Text: "new"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AddedLines() =\n%#v\nwant\n%#v", got, want)
	}
	idx := ParseDiff(addedDiff)
	for _, a := range got {
		if !idx.Has(a.File, a.Line) {
			t.Errorf("%s:%d is not in ParseDiff's index: the two disagree about line numbers", a.File, a.Line)
		}
	}
}

func TestAddedLinesOfAnEmptyDiffIsEmpty(t *testing.T) {
	if got := AddedLines(""); len(got) != 0 {
		t.Errorf("AddedLines(\"\") = %#v, want none", got)
	}
}

// A hunk that no "+++" header names belongs to no file to report it under.
func TestAddedLinesSkipsAHunkWithNoFile(t *testing.T) {
	for _, diff := range []string{
		"@@ -0,0 +1 @@\n+orphan\n",
		"+++ b/a.go\ndiff --git a/b.go b/b.go\n@@ -0,0 +1 @@\n+orphan\n",
	} {
		if got := AddedLines(diff); len(got) != 0 {
			t.Errorf("AddedLines(%q) = %#v, want none", diff, got)
		}
	}
}
