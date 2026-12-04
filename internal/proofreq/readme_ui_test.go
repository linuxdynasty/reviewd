package proofreq

import (
	"os"
	"strings"
	"testing"
)

// The README's list of what owes ui-runtime is what an operator acts on.
func TestTheREADMENamesEveryUIExtensionAndDirectory(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "Front-end component, page, and stylesheet changes")
	if !ok {
		t.Fatal("README does not describe ui-runtime")
	}
	sentence, _, _ := strings.Cut(rest, "owe the built-in `ui-runtime`")
	for _, set := range []map[string]bool{uiExts, uiDirExts} {
		for ext := range set {
			// Stylesheets are named together as CSS.
			if ext == ".css" || ext == ".scss" || ext == ".sass" || ext == ".less" {
				continue
			}
			if !strings.Contains(sentence, "`"+ext+"`") {
				t.Errorf("README does not list %s", ext)
			}
		}
	}
	for dir := range uiDirs {
		if !strings.Contains(sentence, "`"+dir+"/`") {
			t.Errorf("README does not list %s/", dir)
		}
	}
}
