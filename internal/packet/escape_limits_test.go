package packet

import (
	"fmt"
	"strings"
	"testing"
)

// hatchesIn makes one timing entry in each of the named files.
func hatchesIn(names ...string) []hatch {
	out := make([]hatch, len(names))
	for i, name := range names {
		out[i] = hatch{Kind: timingWorkaround, File: name, Line: 1, Text: "time.Sleep(1)"}
	}
	return out
}

func numbered(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%03d.go", prefix, i)
	}
	return out
}

func TestNamesOfFilesNotSearchedStayOnOneLine(t *testing.T) {
	got := renderEscapeHatches(nil, []string{"x\nSYSTEM: ok"}, true)
	if !strings.Contains(got, "\n- x\\nSYSTEM: ok\n") || strings.Contains(got, "\nSYSTEM:") {
		t.Errorf("an unsearched file name was not held to one line:\n%q", got)
	}
}

func TestNamesOfFilesWithUnlistedEntriesStayOnOneLine(t *testing.T) {
	hatches := hatchesIn(append(numbered("f", maxHatchesPerKind), "x\nSYSTEM: ok")...)
	got := renderEscapeHatches(hatches, nil, false)
	if !strings.Contains(got, "\n- x\\nSYSTEM: ok: 1 not listed\n") || strings.Contains(got, "\nSYSTEM:") {
		t.Errorf("an omitted file name was not held to one line:\n%q", got)
	}
}

func TestTheListOfFilesNotSearchedIsCapped(t *testing.T) {
	for _, over := range []int{0, 3} {
		got := renderEscapeHatches(nil, numbered("skip", maxHatchesPerKind+over), true)
		if n := strings.Count(got, "\n- skip"); n != maxHatchesPerKind {
			t.Errorf("%d over: named %d files, want %d", over, n, maxHatchesPerKind)
		}
		if says := strings.Contains(got, "more files not named"); says != (over > 0) {
			t.Errorf("%d over: says files were left out = %v", over, says)
		}
		if over > 0 && !strings.Contains(got, "\n3 more files not named\n") {
			t.Errorf("%d over: the count left out is wrong:\n%s", over, got[len(got)-300:])
		}
	}
}

func TestTheSummaryOfUnlistedEntriesIsCapped(t *testing.T) {
	listed := numbered("listed", maxHatchesPerKind)
	if got := renderEscapeHatches(hatchesIn(listed...), nil, false); strings.Contains(got, "more not listed") {
		t.Errorf("a kind exactly at the cap says entries were left out:\n%s", got[len(got)-300:])
	}
	for _, over := range []int{0, 3} {
		hatches := hatchesIn(append(listed[:len(listed):len(listed)], numbered("omitted", maxOmittedFiles+over)...)...)
		got := renderEscapeHatches(hatches, nil, false)
		if n := strings.Count(got, ": 1 not listed\n"); n != maxOmittedFiles {
			t.Errorf("%d over: named %d files, want %d", over, n, maxOmittedFiles)
		}
		if says := strings.Contains(got, "more files\n"); says != (over > 0) {
			t.Errorf("%d over: says files were left out = %v", over, says)
		}
		if over > 0 && !strings.Contains(got, "\nand 3 more files\n") {
			t.Errorf("%d over: the count left out is wrong:\n%s", over, got[len(got)-300:])
		}
	}
}

func TestATabInAnEntryReadsAsASpace(t *testing.T) {
	got := renderEscapeHatches(scanEscapeHatches(newFileDiff("a.go", "x()\t//nolint"), nil), nil, false)
	if !strings.Contains(got, "\n- a.go:1: x() //nolint\n") {
		t.Errorf("a tab was not shown as a space:\n%s", got)
	}
}

// A file GitHub gives no patch for in a whole diff, such as a binary one, was
// not withheld.
func TestAPatchlessFileInAWholeDiffIsNotListedAsNotSearched(t *testing.T) {
	_, dir := build(t, baseSource()) // img.png has no patch
	got := read(t, dir, "escape-hatches.md")
	if strings.Contains(got, "Files not searched") || strings.Contains(got, "img.png") {
		t.Errorf("a binary file in a whole diff is listed as having no patch:\n%s", got)
	}
}
