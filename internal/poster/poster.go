// Package poster turns validated findings into a GitHub review. It is the only
// place reviewd writes to a pull request, and it always posts a COMMENT review,
// so reviewd can neither approve nor block a merge.
package poster

import (
	"context"
	"errors"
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
	// ReactionErr is set when the review posted but the thumbs-up failed. It is
	// not an error from Post: the review exists, and failing would repost it.
	ReactionErr error
}

// Post submits one review for pr and, if nothing blocking was found or
// dropped, adds a thumbs-up. It returns an error only if no review was posted.
func Post(ctx context.Context, c Client, repo string, pr github.PullRequest, rep findings.Report, chk findings.Checked) (Result, error) {
	req := github.ReviewRequest{
		CommitSHA: pr.HeadSHA,
		Body:      renderBody(rep, chk.BodyOnly, chk),
	}
	for _, f := range chk.Inline {
		req.Comments = append(req.Comments, github.ReviewComment{Path: f.File, Line: f.Line, Body: renderFinding(f, false)})
	}

	id, err := c.CreateReview(ctx, repo, pr.Number, req)
	var api *github.APIError
	if err != nil && len(req.Comments) > 0 && errors.As(err, &api) && api.Status == http.StatusUnprocessableEntity {
		// GitHub rejects the whole review when one inline line is not in the
		// diff. Keep every finding by moving them into the body.
		loose := append(append([]findings.Finding(nil), chk.Inline...), chk.BodyOnly...)
		req = github.ReviewRequest{CommitSHA: pr.HeadSHA, Body: renderBody(rep, loose, chk)}
		id, err = c.CreateReview(ctx, repo, pr.Number, req)
	}
	if err != nil {
		return Result{}, err
	}

	res := Result{ReviewID: id, Counts: chk.Counts()}
	if res.Counts.P0+res.Counts.P1 == 0 && chk.RejectedBlocking() == 0 {
		res.ReactionErr = c.AddThumbsUp(ctx, repo, pr.Number)
	}
	return res, nil
}
