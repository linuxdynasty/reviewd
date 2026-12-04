package packet

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

func coreRules(t *testing.T) []proofreq.Custom {
	t.Helper()
	rules, err := proofreq.Compile([]proofreq.Rule{
		{ID: "core-proof", Tier: "contract", Why: "Core suite ran.", Paths: []string{"core/**"}},
		{ID: "go-proof", Tier: "unit", Why: "Go suite ran.", Paths: []string{"**/*.go"}},
	}, proofreq.SourceRepository)
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

// section returns the proof.md section of one requirement.
func section(t *testing.T, proof, id string) string {
	t.Helper()
	_, rest, ok := strings.Cut(proof, "\n## "+id+" (")
	if !ok {
		t.Fatalf("proof.md has no %s section:\n%s", id, proof)
	}
	body, _, _ := strings.Cut(rest, "\n## ")
	return body
}

const previousNote = "Matched only by a previous path, not by any path at the head: "

// The reviewer must be able to see why a rename owes proof, or it can answer
// not_applicable because no listed path touches the surface.
func TestThePacketSaysWhichPreviousPathOwesTheProof(t *testing.T) {
	src := baseSource()
	src.files = []github.File{
		{Filename: "docs/notes.md", PreviousFilename: "core/queue.go", Status: "renamed"},
		{Filename: "moved/y.go", PreviousFilename: "core/y.go", Status: "renamed"},
	}
	p, dir := build(t, src)

	files := read(t, dir, "files.md")
	for _, want := range []string{"- renamed `docs/notes.md` from `core/queue.go` (", "- renamed `moved/y.go` from `core/y.go` ("} {
		if !strings.Contains(files, want) {
			t.Errorf("files.md missing %q:\n%s", want, files)
		}
	}
	// Before and after custom rules: only core/queue.go is queue-shaped.
	want := previousNote + "`core/queue.go` (now `docs/notes.md`).\n"
	if got := section(t, read(t, dir, "proof.md"), "contention"); !strings.Contains(got, want) {
		t.Errorf("Build's contention section missing %q:\n%s", want, got)
	}
	if err := p.ApplyProof(context.Background(), coreRules(t), nil); err != nil {
		t.Fatal(err)
	}
	proof := read(t, dir, "proof.md")
	if got := section(t, proof, "contention"); !strings.Contains(got, want) {
		t.Errorf("contention section missing %q:\n%s", want, got)
	}
	both := previousNote + "`core/queue.go` (now `docs/notes.md`), `core/y.go` (now `moved/y.go`).\n"
	if got := section(t, proof, "core-proof"); !strings.Contains(got, both) {
		t.Errorf("core-proof section missing %q:\n%s", both, got)
	}
	// A path at the head matches these, so there is nothing to explain.
	for _, id := range []string{"focused-tests", "go-proof"} {
		if got := section(t, proof, id); strings.Contains(got, previousNote) {
			t.Errorf("%s matches a head path but says only a previous one does:\n%s", id, got)
		}
	}
}

func TestPreviousPathsCannotStartAPacketLine(t *testing.T) {
	src := baseSource()
	src.files = []github.File{{Filename: "moved/x.go", PreviousFilename: "core/a\n## forged\u202e.go", Status: "renamed"}}
	p, dir := build(t, src)
	if err := p.ApplyProof(context.Background(), coreRules(t), nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"files.md", "proof.md"} {
		got := read(t, dir, name)
		if strings.Contains(got, "\n## forged") || strings.Contains(got, "\u202e") || !strings.Contains(got, `core/a\n## forged\u202e.go`) {
			t.Errorf("%s does not hold the previous path escaped:\n%q", name, got)
		}
	}
}

func renamesOutOfCore(n int) []github.File {
	files := make([]github.File, n)
	for i := range files {
		files[i] = github.File{Filename: fmt.Sprintf("moved/%02d.md", i), PreviousFilename: fmt.Sprintf("core/%02d.md", i), Status: "renamed"}
	}
	return files
}

func TestOneRequirementNamesABoundedNumberOfPreviousPaths(t *testing.T) {
	src := baseSource()
	src.files = renamesOutOfCore(7)
	p, dir := build(t, src)
	if err := p.ApplyProof(context.Background(), coreRules(t), nil); err != nil {
		t.Fatal(err)
	}
	got := section(t, read(t, dir, "proof.md"), "core-proof")
	if !strings.Contains(got, "`core/04.md` (now `moved/04.md`), and 2 more (see files.md).\n") || strings.Contains(got, "core/05.md") {
		t.Errorf("core-proof section does not stop at five renames:\n%s", got)
	}
}

// pollsThenCancelled is cancelled after Err has been asked n times.
type pollsThenCancelled struct {
	context.Context
	n int
}

func (c *pollsThenCancelled) Err() error {
	if c.n > 0 {
		c.n--
		return nil
	}
	return context.Canceled
}

// Naming the previous paths matches the rules again, once per rename, and a
// cancelled review must stop there too. With 50 renames the first pass asks
// at most 100 times, so the 120th ask falls in the later matching.
func TestApplyProofStopsWhileNamingPreviousPaths(t *testing.T) {
	src := baseSource()
	src.files = renamesOutOfCore(50)
	p, dir := build(t, src)
	before := read(t, dir, "proof.md")
	err := p.ApplyProof(&pollsThenCancelled{Context: context.Background(), n: 120}, coreRules(t)[:1], nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ApplyProof() error = %v, want context.Canceled", err)
	}
	if got := read(t, dir, "proof.md"); got != before {
		t.Errorf("proof.md changed:\n%s", got)
	}
}
