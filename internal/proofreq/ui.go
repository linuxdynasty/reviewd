package proofreq

import (
	"path"
	"strings"
)

// uiExts are file types that are a rendered UI wherever they sit: component
// files and stylesheets.
var uiExts = map[string]bool{
	".tsx": true, ".jsx": true, ".vue": true, ".svelte": true, ".astro": true,
	".css": true, ".scss": true, ".sass": true, ".less": true,
}

// uiDirExts are file types that are UI only inside a component or page tree:
// a .ts file there is a component's logic, elsewhere it is likely an API
// client or a build script.
var uiDirExts = map[string]bool{".ts": true, ".js": true, ".mjs": true, ".html": true}

// uiDirs are directory names that hold components or pages.
var uiDirs = map[string]bool{
	"components": true, "pages": true, "views": true, "screens": true, "layouts": true, "widgets": true,
}

// isUISurface reports whether a lowercase changed path is a frontend
// component, page, or stylesheet, which owes proof that it runs in a browser.
// Tests and documentation are not.
func isUISurface(lower string) bool {
	if isTest(lower) || isDoc(lower) {
		return false
	}
	ext := path.Ext(lower)
	if uiExts[ext] {
		return true
	}
	if !uiDirExts[ext] {
		return false
	}
	for _, seg := range strings.Split(path.Dir(lower), "/") {
		if uiDirs[seg] {
			return true
		}
	}
	return false
}
