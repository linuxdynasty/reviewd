package packet

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// A rename changes both paths, so requirements follow both. Everything that
// lists, scans or anchors files still names only the path that exists at the
// head; files.md and proof.md mention the previous one only as an annotation.
func TestARenameOwesTheOldPathsProofWithoutListingItAsAFile(t *testing.T) {
	src := baseSource()
	src.files = []github.File{
		{Filename: "docs/notes.md", PreviousFilename: "core/queue.go", Status: "renamed"},
		{Filename: "moved/y.go", PreviousFilename: "core/old_name_test.go", Status: "renamed"},
	}
	// GitHub refuses the diff, so reviewd rebuilds it from the file list.
	src.diffErr = &github.APIError{Status: 406}
	p, dir := build(t, src)

	// Only the old path core/queue.go is queue-shaped.
	for _, stage := range []string{"Build", "ApplyProof"} {
		if stage == "ApplyProof" {
			if err := p.ApplyProof(context.Background(), nil, nil); err != nil {
				t.Fatal(err)
			}
		}
		ids := proofreq.IDs(p.ProofRequirements)
		if !slices.Contains(ids, "contention") {
			t.Errorf("%s requirements = %v, want contention from the renamed queue file", stage, ids)
		}
		for _, name := range []string{"files.md", "proof.md", "escape-hatches.md"} {
			got := read(t, dir, name)
			for _, old := range []string{"core/queue.go", "core/old_name_test.go"} {
				listed := strings.Contains(got, "\n- `"+old) || strings.Contains(got, " renamed `"+old)
				if listed || (name == "escape-hatches.md" && strings.Contains(got, old)) {
					t.Errorf("after %s, %s lists %s, which is not a file at the head:\n%s", stage, name, old, got)
				}
			}
		}
		if strings.Contains(p.Diff, "core/") {
			t.Errorf("after %s, the diff findings anchor to names an old path:\n%s", stage, p.Diff)
		}
	}
}
