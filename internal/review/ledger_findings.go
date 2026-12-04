package review

import (
	"path"

	"github.com/linuxdynasty/reviewd/internal/findings"
	"github.com/linuxdynasty/reviewd/internal/ledger"
	"github.com/linuxdynasty/reviewd/internal/poster"
)

// ledgerFindings returns the accepted findings, inline and body-only, in the
// form the ledger keeps. Rejected findings are left out: their evidence failed.
// The text comes from the engine and, for the directory, the pull request, and
// will be stored and later printed, so it is passed through poster.PlainText.
func ledgerFindings(c findings.Checked) []ledger.Finding {
	var out []ledger.Finding
	for _, list := range [][]findings.Finding{c.Inline, c.BodyOnly} {
		for _, f := range list {
			out = append(out, ledger.Finding{
				Severity:   f.Severity,
				Confidence: f.Confidence,
				Class:      poster.PlainText(f.Class),
				Dir:        poster.PlainText(findingDir(f.File)),
				Contract:   poster.PlainText(f.Contract),
				Title:      poster.PlainText(f.Title),
			})
		}
	}
	return out
}

// findingDir is the directory of a repository-relative file path, "." for a
// file at the root.
func findingDir(file string) string { return path.Dir(file) }
