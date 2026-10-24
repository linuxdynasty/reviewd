// Package poster turns validated findings into a GitHub review. It is the only
// place reviewd writes to a pull request, and it always posts a COMMENT review,
// so reviewd can neither approve nor block a merge.
package poster

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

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

// ErrSecretInOutput means the engine's output contained a credential reviewd
// knows. Nothing is posted: the output came from a session that read it.
var ErrSecretInOutput = errors.New("poster: the engine output contains a credential; refusing to post")

// Marker is the hidden text appended to every review body. It lets a later run
// recognize that this head was already reviewed even if the ledger write failed.
func Marker(headSHA string) string { return "<!-- reviewd:head=" + headSHA + " -->" }

// Post is PostGuarded with no known secrets.
func Post(ctx context.Context, c Client, repo string, pr github.PullRequest, rep findings.Report, chk findings.Checked) (Result, error) {
	return PostGuarded(ctx, c, repo, pr, rep, chk, nil)
}

// PostGuarded posts one review for pr and, if nothing blocking was found or
// dropped, adds a thumbs-up. If any engine text contains one of secrets (or its
// base64 form as git sends it) it posts nothing and returns ErrSecretInOutput.
// It returns an error only if no review was posted.
func PostGuarded(ctx context.Context, c Client, repo string, pr github.PullRequest, rep findings.Report, chk findings.Checked, secrets []string) (Result, error) {
	if leaksAny(rep, chk, secrets) {
		return Result{}, ErrSecretInOutput
	}
	req := github.ReviewRequest{
		CommitSHA: pr.HeadSHA,
		Body:      withMarker(renderBody(rep, chk.BodyOnly, chk), pr.HeadSHA),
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
		req = github.ReviewRequest{CommitSHA: pr.HeadSHA, Body: withMarker(renderBody(rep, loose, chk), pr.HeadSHA)}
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

func withMarker(body, head string) string { return body + "\n\n" + Marker(head) + "\n" }

// leaksAny reports whether any engine-provided text contains a secret.
func leaksAny(rep findings.Report, chk findings.Checked, secrets []string) bool {
	var needles []string
	for _, s := range secrets {
		if s == "" {
			continue
		}
		needles = append(needles, s, base64.StdEncoding.EncodeToString([]byte("x-access-token:"+s)))
	}
	if len(needles) == 0 {
		return false
	}
	texts := append([]string{rep.Verdict, rep.ProofTier}, rep.Summary...)
	texts = append(texts, rep.NotChecked...)
	all := append(append([]findings.Finding(nil), chk.Inline...), chk.BodyOnly...)
	for _, r := range chk.Rejected {
		all = append(all, r.Finding)
	}
	for _, f := range all {
		texts = append(texts, f.Class, f.Title, f.File, f.Quote, f.Contract, f.Verification, f.Fix)
	}
	for _, t := range texts {
		for _, n := range needles {
			if strings.Contains(t, n) {
				return true
			}
		}
	}
	return false
}
