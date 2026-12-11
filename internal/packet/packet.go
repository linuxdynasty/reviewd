// Package packet gathers everything the reviewer needs about one pull request
// and writes it to files beside the checkout: the description, the diff, the
// CI results, and earlier reviews. reviewd fetches it, so the engine needs no
// GitHub credential.
//
// Text written by pull request authors and commenters is untrusted. It is
// fenced between markers that carry a random value, so no text inside can
// forge the end of the fence, and is introduced as a claim to verify rather
// than an instruction.
package packet

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/linuxdynasty/reviewd/internal/findings"
	"github.com/linuxdynasty/reviewd/internal/github"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

// MaxDiffBytes caps the diff written to the packet. A larger diff is cut on a
// line boundary and the packet says so, so the reviewer reports what it could
// not see instead of guessing.
const MaxDiffBytes = 2 << 20

// Source is the part of the GitHub client the packet needs.
type Source interface {
	GetPull(ctx context.Context, repo string, number int) (github.PullDetail, error)
	GetDiff(ctx context.Context, repo string, number int) (string, error)
	ListFiles(ctx context.Context, repo string, number int) ([]github.File, error)
	ListCheckRuns(ctx context.Context, repo, sha string) ([]github.CheckRun, error)
	ListReviews(ctx context.Context, repo string, number int) ([]github.Review, error)
	ListReviewComments(ctx context.Context, repo string, number int) ([]github.PRComment, error)
}

// Packet describes what Build wrote.
type Packet struct {
	// Dir is the directory holding the packet files.
	Dir string
	// Pull is the pull request as fetched.
	Pull github.PullDetail
	// Diff is the diff text the reviewer saw. Inline comments can anchor only
	// to lines in it.
	Diff string
	// DiffTruncated is true when the reviewer did not see the whole diff.
	DiffTruncated bool
	// Reviews are the reviews already on the pull request.
	Reviews []github.Review
	// ProofRequirements is the proof computed from the changed paths. The
	// engine accounts for each in its proof rows, and validation holds the
	// review to them.
	ProofRequirements []proofreq.Requirement
	// CIVerified holds, by requirement id, the passing CI checks that
	// already prove it. The review is not held to those requirements.
	CIVerified map[string][]string
	// EscapeHatches counts the suppressions and workarounds the change adds,
	// as listed in escape-hatches.md.
	EscapeHatches int

	// files and checks are kept so ApplyProof can recompute proof.md.
	files  []github.File
	checks []github.CheckRun
}

// Build fetches the packet for pull request number of repo and writes it to
// dir. headSHA is the commit being reviewed; if the pull request has moved on,
// Build fails so the packet and the checkout never describe different commits.
// self is the login reviewd posts as, used to recognize its earlier findings.
func Build(ctx context.Context, src Source, repo string, number int, headSHA, self, dir string) (Packet, error) {
	pull, err := src.GetPull(ctx, repo, number)
	if err != nil {
		return Packet{}, fmt.Errorf("packet: pull request: %w", err)
	}
	if pull.HeadSHA != headSHA {
		return Packet{}, fmt.Errorf("packet: pull request head moved: reviewing %s but GitHub now has %s", headSHA, pull.HeadSHA)
	}
	files, err := src.ListFiles(ctx, repo, number)
	if err != nil {
		return Packet{}, fmt.Errorf("packet: files: %w", err)
	}
	diff, truncated, err := fetchDiff(ctx, src, repo, number, files)
	if err != nil {
		return Packet{}, err
	}
	checks, err := src.ListCheckRuns(ctx, repo, headSHA)
	if err != nil {
		return Packet{}, fmt.Errorf("packet: checks: %w", err)
	}
	reviews, err := src.ListReviews(ctx, repo, number)
	if err != nil {
		return Packet{}, fmt.Errorf("packet: reviews: %w", err)
	}
	comments, err := src.ListReviewComments(ctx, repo, number)
	if err != nil {
		return Packet{}, fmt.Errorf("packet: review comments: %w", err)
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Packet{}, fmt.Errorf("packet: %w", err)
	}
	// The scan reads the whole diff fetched, past what the engine is shown.
	// Here truncated still means only that GitHub withheld the whole diff.
	hatches := scanEscapeHatches(diff, files)
	hatchReport := renderEscapeHatches(hatches, unpatched(files, truncated), truncated)
	shown, note := limitDiff(diff)
	if note != "" {
		truncated = true
	}
	reqs, previous, err := changeProof(ctx, files, nil)
	if err != nil {
		return Packet{}, fmt.Errorf("packet: %w", err)
	}
	verified := ciVerified(reqs, files, checks, pull.FromFork)
	out := map[string]string{
		"pr.md":            renderPull(repo, pull),
		"diff.patch":       shown + note,
		"files.md":         renderFiles(files),
		"checks.md":        renderChecks(checks),
		"proof.md":         renderProof(proofInput{files: files, checks: checks, body: pull.Body, reqs: reqs, verified: verified, previous: previous}),
		"prior-reviews.md": renderPrior(reviews, comments, self),
	}
	out["escape-hatches.md"] = hatchReport
	for name, body := range out {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			return Packet{}, fmt.Errorf("packet: %w", err)
		}
	}
	return Packet{Dir: dir, Pull: pull, Diff: shown, DiffTruncated: truncated, Reviews: reviews, ProofRequirements: reqs, CIVerified: verified, EscapeHatches: len(hatches), files: files, checks: checks}, nil
}

// fetchDiff returns the full diff, or one rebuilt from per-file patches when
// GitHub refuses to serve a diff that large. Other errors, such as a rate
// limit, are returned so the poller can react to them.
func fetchDiff(ctx context.Context, src Source, repo string, number int, files []github.File) (diff string, truncated bool, err error) {
	diff, err = src.GetDiff(ctx, repo, number)
	if err == nil {
		return diff, false, nil
	}
	var api *github.APIError
	if !errors.As(err, &api) || (api.Status != http.StatusNotAcceptable && api.Status != http.StatusUnprocessableEntity) {
		return "", false, fmt.Errorf("packet: diff: %w", err)
	}
	var b strings.Builder
	var omitted []string
	for _, f := range files {
		if f.Patch == "" {
			omitted = append(omitted, quotedName(f.Filename))
			continue
		}
		// The author chose the name, and git allows a newline in one.
		from, to := findings.GitQuote("a/"+f.Filename), findings.GitQuote("b/"+f.Filename)
		fmt.Fprintf(&b, "diff --git %s %s\n--- %s\n+++ %s\n%s\n", from, to, from, to, f.Patch)
	}
	if len(omitted) > 0 {
		fmt.Fprintf(&b, "\n[reviewd: GitHub gave no patch for %d files, so their changes are not shown: %s]\n",
			len(omitted), strings.Join(omitted, ", "))
	}
	return b.String(), true, nil
}

// limitDiff cuts diff to MaxDiffBytes on a line boundary. note is empty when
// nothing was cut.
func limitDiff(diff string) (shown, note string) {
	if len(diff) <= MaxDiffBytes {
		return diff, ""
	}
	cut := strings.LastIndex(diff[:MaxDiffBytes], "\n") + 1
	return diff[:cut], fmt.Sprintf("\n[reviewd: diff truncated at %d bytes; the rest was not shown]\n", cut)
}

// marker returns a fence label that text inside the fence cannot predict.
func marker(label string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("packet: no randomness: " + err.Error())
	}
	return label + " " + hex.EncodeToString(b[:])
}
