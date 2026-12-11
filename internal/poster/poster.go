// Package poster turns validated findings into a GitHub review. It is the only
// place reviewd writes to a pull request, and it always posts a COMMENT review,
// so reviewd can neither approve nor block a merge.
package poster

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/linuxdynasty/reviewd/internal/findings"
	"github.com/linuxdynasty/reviewd/internal/github"
)

// Client is the part of the GitHub client the poster uses.
type Client interface {
	CreateReview(ctx context.Context, repo string, number int, req github.ReviewRequest) (int64, error)
	AddThumbsUp(ctx context.Context, repo string, number int) error
}

// Result reports what was posted.
type Result struct {
	ReviewID int64
	// Counts are the accepted findings by severity.
	Counts findings.Counts
	// MissingProof counts required proof tiers that were absent or unevidenced.
	MissingProof int
	// RejectedBlocking counts P0/P1 findings dropped by validation.
	RejectedBlocking int
	// Blocking is true when the review finds a code defect: any P0/P1, or a
	// rejected finding that claimed one. Proof that was not shown is reported
	// in MissingProof and does not set it: that is a gap in the evidence, not
	// a defect in the change.
	Blocking bool
	// ReactionErr is set when the review posted but the thumbs-up failed. It is
	// not an error from Post: the review exists, and failing would repost it.
	ReactionErr error
}

// ErrSecretInOutput means the engine's output contained a credential reviewd
// knows. Nothing is posted: the output came from a session that read it.
var ErrSecretInOutput = errors.New("poster: the engine output contains a credential; refusing to post")

// Marker is the hidden text appended to every review body. It lets a later run
// recognize that this head was already reviewed even if the ledger write failed.
func Marker(headSHA string) string { return "<!-- reviewd:head=" + headSHA + " -->" }

// VerdictMarker is the machine-readable verdict tag appended to every review
// body alongside Marker so merge gates can detect blocking body-only reviews
// even when zero inline review threads were opened. The verdict is about the
// code: missing_proof counts the proof not shown and does not change it.
func VerdictMarker(blocking bool, counts findings.Counts, missingProof, rejectedBlocking int) string {
	verdict := "clean"
	if blocking {
		verdict = "blocking"
	}
	return fmt.Sprintf("<!-- reviewd:verdict=%s p0=%d p1=%d p2=%d p3=%d missing_proof=%d rejected_blocking=%d -->",
		verdict, counts.P0, counts.P1, counts.P2, counts.P3, missingProof, rejectedBlocking)
}

// Post is PostGuarded with no known secrets.
func Post(ctx context.Context, c Client, repo string, pr github.PullRequest, rep findings.Report, chk findings.Checked) (Result, error) {
	return PostGuarded(ctx, c, repo, pr, rep, chk, nil)
}

// PostGuarded posts one review for pr and, if nothing blocking was found or
// dropped, adds a thumbs-up. If any engine text contains one of secrets, in any
// of the forms leaksAny recognizes (plain, base64 as git sends it, hex,
// percent-encoded, or spread out with separators), it posts nothing and
// returns ErrSecretInOutput.
// It returns an error only if no review was posted.
func PostGuarded(ctx context.Context, c Client, repo string, pr github.PullRequest, rep findings.Report, chk findings.Checked, secrets []string) (Result, error) {
	if leaksAny(rep, chk, secrets) {
		return Result{}, ErrSecretInOutput
	}
	counts := chk.Counts()
	missingProof := len(chk.MissingProof)
	rejectedBlocking := chk.RejectedBlocking()
	blocking := counts.P0+counts.P1 > 0 || rejectedBlocking > 0
	verdictTag := VerdictMarker(blocking, counts, missingProof, rejectedBlocking)

	req := github.ReviewRequest{
		CommitSHA: pr.HeadSHA,
		Body:      withMarkers(renderBody(rep, chk.BodyOnly, chk), pr.HeadSHA, verdictTag),
	}
	for _, f := range chk.Inline {
		req.Comments = append(req.Comments, github.ReviewComment{Path: f.File, Line: f.Line, Body: renderFinding(f, false)})
	}

	// The fields were checked above in the order the engine gave them; what a
	// reader sees is these bytes, where other text sits between the fields.
	if leaksRendered(req, secrets) {
		return Result{}, ErrSecretInOutput
	}

	id, err := c.CreateReview(ctx, repo, pr.Number, req)
	var api *github.APIError
	if err != nil && len(req.Comments) > 0 && errors.As(err, &api) && api.Status == http.StatusUnprocessableEntity {
		// GitHub rejects the whole review when one inline line is not in the
		// diff. Keep every finding by moving them into the body.
		loose := append(append([]findings.Finding(nil), chk.Inline...), chk.BodyOnly...)
		req = github.ReviewRequest{CommitSHA: pr.HeadSHA, Body: withMarkers(renderBody(rep, loose, chk), pr.HeadSHA, verdictTag)}
		if leaksRendered(req, secrets) {
			return Result{}, ErrSecretInOutput
		}
		id, err = c.CreateReview(ctx, repo, pr.Number, req)
	}
	if err != nil {
		return Result{}, err
	}

	res := Result{
		ReviewID:         id,
		Counts:           counts,
		MissingProof:     missingProof,
		RejectedBlocking: rejectedBlocking,
		Blocking:         blocking,
	}
	// The thumbs-up is the all-clear, so it waits until every required proof is
	// shown too.
	if !blocking && missingProof == 0 {
		res.ReactionErr = c.AddThumbsUp(ctx, repo, pr.Number)
	}
	return res, nil
}

// leaksRendered reports whether the review as it will be posted holds a secret:
// the body and each inline comment, alone and read together.
func leaksRendered(req github.ReviewRequest, secrets []string) bool {
	texts := make([]string, 0, 1+len(req.Comments))
	texts = append(texts, req.Body)
	for _, c := range req.Comments {
		texts = append(texts, c.Body)
	}
	return LeaksTexts(texts, secrets)
}

func withMarkers(body, head, verdictTag string) string {
	return body + "\n\n" + Marker(head) + "\n" + verdictTag + "\n"
}
