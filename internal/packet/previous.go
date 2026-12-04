package packet

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// maxPreviousPaths caps how many renames one requirement names in proof.md;
// files.md names every one.
const maxPreviousPaths = 5

// previousOnly returns, keyed by requirement id, the renames whose previous
// path matches a requirement that no path at the head matches. It is for
// explaining proof.md only: a previous path is not a file of the change.
func previousOnly(ctx context.Context, files []github.File, custom []proofreq.Custom) (map[string][]github.File, error) {
	head, err := proofreq.ForFilesWith(ctx, filenames(files), custom)
	if err != nil {
		return nil, err
	}
	atHead := proofreq.IDs(head)
	out := map[string][]github.File{}
	for _, f := range files {
		if f.PreviousFilename == "" {
			continue
		}
		before, err := proofreq.ForFilesWith(ctx, []string{f.PreviousFilename}, custom)
		if err != nil {
			return nil, err
		}
		for _, id := range proofreq.IDs(before) {
			if !slices.Contains(atHead, id) {
				out[id] = append(out[id], f)
			}
		}
	}
	return out, nil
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
