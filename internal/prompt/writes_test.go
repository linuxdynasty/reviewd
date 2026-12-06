package prompt

import (
	"testing"
	"time"
)

// TestRunChecksWritesAndInstallsOnlyUnderTheScratchDirectory holds for both
// shells: a sandbox may still let a command write the workspace.
func TestRunChecksWritesAndInstallsOnlyUnderTheScratchDirectory(t *testing.T) {
	for _, sandboxed := range []bool{true, false} {
		text := built(t, 30*time.Minute, true, sandboxed)
		wantAll(t, "run checks", text,
			"write and install only under the scratch directory",
			"no global or user-wide install",
			"pip install outside a virtual environment under $d",
			"npm install -g",
			"go install without gobin under $d",
			"runs in a copy under $d",
			// Go keeps checksum database state in GOPATH, and needs its
			// temporary directories to exist.
			"gopath=$d/gopath", "tmpdir=$d/tmp", "mkdir -p $d/tmp $d/gotmp",
			"gomodcache=${gomodcache:-$d/gomod}",
			"missing module or a read-only module-cache error",
			"read-only cache path reviewd sets in the environment")
	}
	wantNone(t, "static", built(t, 30*time.Minute, false, false), "write and install only", "gopath=")
}

// TestPostureDoesNotForbidTheDownloadTheShellSectionAllows keeps the rule
// about rule files from reading as a ban on every network use, or as a claim
// that the network is out of reach.
func TestPostureDoesNotForbidTheDownloadTheShellSectionAllows(t *testing.T) {
	for _, run := range []bool{true, false} {
		text := built(t, 30*time.Minute, run, false)
		wantAll(t, "posture", text,
			"connect to a service or host this prompt does not allow, or write to the pull request: none of that is allowed here")
		wantNone(t, "posture", text, "reach the network, or write to the pull request", "possible from here")
	}
}
