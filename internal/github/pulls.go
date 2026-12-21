package github

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// PullDetail is a pull request with the fields a review packet needs.
type PullDetail struct {
	PullRequest
	// Body is the description the author wrote. Its claims are unproven until
	// the reviewer checks them against the diff.
	Body string
	// FromFork is true unless the head branch is in the base repository, judged by
	// repository id. Only
	// people with write access can push a branch there; anyone can open a pull
	// request from a fork. A head repository GitHub does not report (a deleted
	// fork) counts as a fork.
	FromFork bool
	// State is "open" or "closed"; Merged is true for a merged pull request.
	State  string
	Merged bool
	// ChangedFiles, Additions and Deletions are GitHub's own totals, which the
	// reviewer can compare with figures quoted in the description.
	ChangedFiles, Additions, Deletions int
}

// File is one changed file. Patch is empty for binary or very large files.
type File struct {
	Filename string
	// PreviousFilename is the name a renamed file had before the change, and
	// empty otherwise. No file by that name is part of the change's head.
	PreviousFilename string
	Status           string
	Additions        int
	Deletions        int
	Patch            string
}

// CheckRun is one CI check on a commit. Conclusion is empty while the check
// is still running.
type CheckRun struct {
	Name       string
	Status     string
	Conclusion string
}

// Review is a submitted pull request review.
type Review struct {
	ID        int64
	State     string
	Body      string
	CommitSHA string
	Author    string
}

// PRComment is an inline review comment already on a pull request.
type PRComment struct {
	ID        int64
	Path      string
	Line      int
	Body      string
	CommitSHA string
	Author    string
	// InReplyTo is the id of the comment this one answers, or 0.
	InReplyTo int64
}

// ReviewComment is an inline comment to post with a review.
type ReviewComment struct {
	Path string
	Line int
	Body string
}

// ReviewRequest is a review to post. The event is always COMMENT: reviewd
// never approves or requests changes, so it cannot gate or unblock a merge.
type ReviewRequest struct {
	// CommitSHA pins the review to the head that was reviewed.
	CommitSHA string
	Body      string
	Comments  []ReviewComment
}

// GetPull returns one pull request with its description and totals.
func (c *Client) GetPull(ctx context.Context, repo string, number int) (PullDetail, error) {
	var raw struct {
		Number       int    `json:"number"`
		Title        string `json:"title"`
		Body         string `json:"body"`
		Draft        bool   `json:"draft"`
		State        string `json:"state"`
		Merged       bool   `json:"merged"`
		ChangedFiles int    `json:"changed_files"`
		Additions    int    `json:"additions"`
		Deletions    int    `json:"deletions"`
		Head         struct {
			SHA  string `json:"sha"`
			Repo *struct {
				ID int64 `json:"id"`
			} `json:"repo"`
		} `json:"head"`
		Base struct {
			SHA  string `json:"sha"`
			Ref  string `json:"ref"`
			Repo *struct {
				ID            int64  `json:"id"`
				DefaultBranch string `json:"default_branch"`
			} `json:"repo"`
		} `json:"base"`
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		AuthorAssociation string    `json:"author_association"`
		UpdatedAt         time.Time `json:"updated_at"`
	}
	if _, err := c.getFor(ctx, ownerOf(repo), c.pullURL(repo, number, ""), &raw); err != nil {
		return PullDetail{}, err
	}
	// Repository ids, not names: a name can be renamed, differ only in case, or
	// fold to the same text under Unicode comparison. An absent or zero id is an
	// unknown source, and an unknown source is a fork.
	fork := raw.Head.Repo == nil || raw.Base.Repo == nil ||
		raw.Head.Repo.ID == 0 || raw.Base.Repo.ID == 0 || raw.Head.Repo.ID != raw.Base.Repo.ID
	defaultBranch := ""
	if raw.Base.Repo != nil {
		defaultBranch = raw.Base.Repo.DefaultBranch
	}
	return PullDetail{
		FromFork: fork,
		PullRequest: PullRequest{Number: raw.Number, Title: raw.Title, Draft: raw.Draft,
			HeadSHA: raw.Head.SHA, BaseRef: raw.Base.Ref, BaseSHA: raw.Base.SHA,
			DefaultBranch: defaultBranch, Author: raw.User.Login,
			AuthorAssociation: raw.AuthorAssociation, UpdatedAt: raw.UpdatedAt},
		Body: raw.Body, State: raw.State, Merged: raw.Merged,
		ChangedFiles: raw.ChangedFiles, Additions: raw.Additions, Deletions: raw.Deletions,
	}, nil
}

// GetDiff returns the unified diff of a pull request. GitHub refuses diffs
// above its size limit; that surfaces as an *APIError, and ListFiles still
// works for those.
func (c *Client) GetDiff(ctx context.Context, repo string, number int) (string, error) {
	body, _, err := c.do(ctx, ownerOf(repo), "GET", c.pullURL(repo, number, ""), "application/vnd.github.diff", nil)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// ListFiles lists the changed files of a pull request.
func (c *Client) ListFiles(ctx context.Context, repo string, number int) ([]File, error) {
	type fileJSON struct {
		Filename         string `json:"filename"`
		PreviousFilename string `json:"previous_filename"`
		Status           string `json:"status"`
		Additions        int    `json:"additions"`
		Deletions        int    `json:"deletions"`
		Patch            string `json:"patch"`
	}
	raw, err := collectFor[fileJSON](ctx, c, ownerOf(repo), "/repos/"+repo+"/pulls/"+strconv.Itoa(number)+"/files?per_page=100")
	if err != nil {
		return nil, err
	}
	files := make([]File, len(raw))
	for i, f := range raw {
		files[i] = File(f)
	}
	return files, nil
}

// ListCheckRuns lists the CI checks of a commit.
func (c *Client) ListCheckRuns(ctx context.Context, repo, sha string) ([]CheckRun, error) {
	var runs []CheckRun
	owner := ownerOf(repo)
	next := c.baseURL + "/repos/" + repo + "/commits/" + url.PathEscape(sha) + "/check-runs?per_page=100"
	for page := 0; next != ""; page++ {
		if page >= maxPages {
			return nil, fmt.Errorf("github: check runs of %s: more than %d pages", sha, maxPages)
		}
		var wrapper struct {
			CheckRuns []struct {
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
			} `json:"check_runs"`
		}
		n, err := c.getFor(ctx, owner, next, &wrapper)
		if err != nil {
			return nil, err
		}
		for _, r := range wrapper.CheckRuns {
			runs = append(runs, CheckRun(r))
		}
		next = n
	}
	return runs, nil
}

// ListReviews lists the submitted reviews of a pull request.
func (c *Client) ListReviews(ctx context.Context, repo string, number int) ([]Review, error) {
	type reviewJSON struct {
		ID       int64  `json:"id"`
		State    string `json:"state"`
		Body     string `json:"body"`
		CommitID string `json:"commit_id"`
		User     struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	raw, err := collectFor[reviewJSON](ctx, c, ownerOf(repo), "/repos/"+repo+"/pulls/"+strconv.Itoa(number)+"/reviews?per_page=100")
	if err != nil {
		return nil, err
	}
	out := make([]Review, len(raw))
	for i, r := range raw {
		out[i] = Review{ID: r.ID, State: r.State, Body: r.Body, CommitSHA: r.CommitID, Author: r.User.Login}
	}
	return out, nil
}

// ListReviewComments lists the inline review comments of a pull request,
// including replies.
func (c *Client) ListReviewComments(ctx context.Context, repo string, number int) ([]PRComment, error) {
	type commentJSON struct {
		ID        int64  `json:"id"`
		Path      string `json:"path"`
		Line      int    `json:"line"`
		Body      string `json:"body"`
		CommitID  string `json:"commit_id"`
		InReplyTo int64  `json:"in_reply_to_id"`
		User      struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	raw, err := collectFor[commentJSON](ctx, c, ownerOf(repo), "/repos/"+repo+"/pulls/"+strconv.Itoa(number)+"/comments?per_page=100")
	if err != nil {
		return nil, err
	}
	out := make([]PRComment, len(raw))
	for i, m := range raw {
		out[i] = PRComment{ID: m.ID, Path: m.Path, Line: m.Line, Body: m.Body,
			CommitSHA: m.CommitID, Author: m.User.Login, InReplyTo: m.InReplyTo}
	}
	return out, nil
}

// CreateReview posts a COMMENT review and returns its id. GitHub rejects the
// whole review with a 422 if any inline line is not part of the diff; callers
// handle that by dropping the bad comments and retrying.
func (c *Client) CreateReview(ctx context.Context, repo string, number int, req ReviewRequest) (int64, error) {
	type commentJSON struct {
		Path string `json:"path"`
		Line int    `json:"line"`
		Side string `json:"side"`
		Body string `json:"body"`
	}
	payload := struct {
		CommitID string        `json:"commit_id"`
		Body     string        `json:"body"`
		Event    string        `json:"event"`
		Comments []commentJSON `json:"comments,omitempty"`
	}{CommitID: req.CommitSHA, Body: req.Body, Event: "COMMENT"}
	for _, m := range req.Comments {
		payload.Comments = append(payload.Comments, commentJSON{Path: m.Path, Line: m.Line, Side: "RIGHT", Body: m.Body})
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if _, err := c.postFor(ctx, ownerOf(repo), c.pullURL(repo, number, "/reviews"), payload, &out); err != nil {
		return 0, err
	}
	return out.ID, nil
}

// AddThumbsUp reacts to the pull request with +1.
func (c *Client) AddThumbsUp(ctx context.Context, repo string, number int) error {
	u := c.baseURL + "/repos/" + repo + "/issues/" + strconv.Itoa(number) + "/reactions"
	_, err := c.postFor(ctx, ownerOf(repo), u, map[string]string{"content": "+1"}, nil)
	return err
}

func (c *Client) pullURL(repo string, number int, suffix string) string {
	return c.baseURL + "/repos/" + repo + "/pulls/" + strconv.Itoa(number) + suffix
}

// DefaultBranch returns the repository's default branch.
func (c *Client) DefaultBranch(ctx context.Context, repo string) (string, error) {
	var out struct {
		DefaultBranch string `json:"default_branch"`
	}
	if _, err := c.getFor(ctx, ownerOf(repo), c.baseURL+"/repos/"+repo, &out); err != nil {
		return "", err
	}
	return out.DefaultBranch, nil
}

// CommitStatus is a GitHub commit status published on a PR head commit.
type CommitStatus struct {
	// State is one of "pending", "success", "failure", or "error".
	State string
	// Context names the status check, for example "reviewd".
	Context string
	// Description is a short summary (truncated to GitHub's 140-character limit).
	Description string
	// TargetURL optionally links to the review comment on GitHub.
	TargetURL string
}

// maxStatusDescription is GitHub's maximum length for a commit status description.
const maxStatusDescription = 140

// CreateCommitStatus publishes a commit status on sha in repo.
func (c *Client) CreateCommitStatus(ctx context.Context, repo, sha string, status CommitStatus) error {
	desc := status.Description
	if len(desc) > maxStatusDescription {
		desc = desc[:maxStatusDescription]
	}
	payload := struct {
		State       string `json:"state"`
		Context     string `json:"context"`
		Description string `json:"description,omitempty"`
		TargetURL   string `json:"target_url,omitempty"`
	}{
		State:       status.State,
		Context:     status.Context,
		Description: desc,
		TargetURL:   status.TargetURL,
	}
	u := c.baseURL + "/repos/" + repo + "/statuses/" + url.PathEscape(sha)
	_, err := c.postFor(ctx, ownerOf(repo), u, payload, nil)
	return err
}
