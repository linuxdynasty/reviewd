package packet

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// maxPreviousPaths caps how many renames one requirement names in proof.md;
// files.md names every one.
const maxPreviousPaths = 5

// changeProof returns the proof files owe and, keyed by requirement id, the
// renames whose previous path matches a requirement that no path at the head
// matches. A rename changes the path a file left as well as the one it took,
// so moving code out of a guarded tree cannot shed that tree's proof. The
// renames are for explaining proof.md only: a previous path is not a file of
// the change.
func changeProof(ctx context.Context, files []github.File, custom []proofreq.Custom) ([]proofreq.Requirement, map[string][]github.File, error) {
	var renames []github.File
	var previous []string
	for _, f := range files {
		if f.PreviousFilename != "" {
			renames = append(renames, f)
			previous = append(previous, f.PreviousFilename)
		}
	}
	change, err := proofreq.ForChange(ctx, filenames(files), previous, custom)
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string][]github.File, len(change.PreviousOnly))
	for id, indices := range change.PreviousOnly {
		for _, i := range indices {
			out[id] = append(out[id], renames[i])
		}
	}
	return change.Requirements, out, nil
}

// writePreviousOnly says which previous paths a requirement matched, so the
// reviewer does not dismiss it because no listed file touches the surface.
func writePreviousOnly(w io.Writer, renames []github.File) {
	if len(renames) == 0 {
		return
	}
	shown := renames[:min(len(renames), maxPreviousPaths)]
	names := make([]string, len(shown))
	for i, f := range shown {
		names[i] = fmt.Sprintf("`%s` (now `%s`)", safeName(f.PreviousFilename), safeName(f.Filename))
	}
	more := ""
	if n := len(renames) - len(shown); n > 0 {
		more = fmt.Sprintf(", and %d more (see files.md)", n)
	}
	fmt.Fprintf(w, "- Matched only by a previous path, not by any path at the head: %s%s.\n", strings.Join(names, ", "), more)
}
